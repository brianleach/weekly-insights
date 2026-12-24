package coach

import (
	"fmt"
	"html"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AppliedProjects is every project directory in applied.jsonl with at least
// one fix still applied, as its records name it, sorted.
func AppliedProjects(reportsDir string) ([]string, error) {
	recs, err := allRecords(reportsDir)
	if err != nil {
		return nil, err
	}
	byProject := map[string][]Record{}
	for _, r := range recs {
		if r.Project != "" {
			byProject[r.Project] = append(byProject[r.Project], r)
		}
	}
	var out []string
	for dir, rs := range byProject {
		if len(Active(rs)) > 0 {
			out = append(out, dir)
		}
	}
	slices.Sort(out)
	return out, nil
}

// ProjectRow is one project's window in the ranked list of coach --projects.
// Error replaces the proposals when one of the project's own files cannot be
// read.
type ProjectRow struct {
	Project string `json:"project"`
	// Found says whether the directory still exists. Nothing is proposed for
	// one that does not: there is no CLAUDE.md to compare with or change.
	Found     bool `json:"found"`
	Ranked    bool `json:"ranked"`
	Sessions  int  `json:"sessions"`
	Failures  int  `json:"failures"`
	Avoidable int  `json:"avoidable"`
	// AvoidablePerSession is rounded for reading; ranking uses the counts.
	AvoidablePerSession float64 `json:"avoidable_per_session"`
	// Proposals counts those worth applying: new or reapply_suggested. Top is
	// the first of them.
	Proposals int       `json:"proposals"`
	Top       *Proposal `json:"top"`
	Error     string    `json:"error,omitempty"`
}

// ProjectSection is one directory with fixes still applied: their verdicts, or
// why there are none.
type ProjectSection struct {
	Dir       string
	Verdicts  []Verdict
	NotJudged string
}

// rejected says whether a fix of the project regressed or was removed.
func (s ProjectSection) rejected() bool {
	return slices.ContainsFunc(s.Verdicts, func(v Verdict) bool {
		return v.Outcome == OutcomeRegressed || v.Outcome == OutcomeRemoved
	})
}

// ProjectsPage is what the projects page of the week bundle shows.
type ProjectsPage struct {
	Title string
	// Projects are the window's projects in ranked order, and MinRanked is how
	// many sessions a ranked one has at least.
	Projects  []ProjectRow
	MinRanked int
	// Checked are the directories with applied fixes.
	Checked []ProjectSection
	// Outside says which sessions belong to no project.
	Outside string
	// Flags follow --project DIR in the commands, quoted for the shell.
	Flags string
	// NotRanked and NotChecked say why that half of the page is missing.
	NotRanked, NotChecked string
}

// ProjectsHTML is the projects page of the week bundle. Every project of the
// window has one section, in the order given, with the verdicts on the fixes
// applied to it or to a directory inside it. Applied fixes of any other
// directory follow, those with a regressed or removed one first.
func ProjectsHTML(p ProjectsPage) string {
	var b strings.Builder
	writeHead(&b, p.Title, projectsHead)
	if p.NotRanked != "" {
		fmt.Fprintf(&b, "<p class=\"failed\">The projects could not be ranked, so only applied fixes are shown: %s</p>\n", text(p.NotRanked))
	}
	if p.NotChecked != "" {
		fmt.Fprintf(&b, "<p class=\"failed\">Applied fixes could not be checked: %s</p>\n", text(p.NotChecked))
	}
	if len(p.Projects) > 0 {
		b.WriteString("<p>Most avoidable failures per session first. Nothing here is saved or applied: run a project's command first, " +
			"which saves its proposals, then <code>weekly-insights coach apply --project DIR ID</code> with an ID it prints. " +
			"That shows the change, and <code>--write</code> makes it.</p>\n")
	}
	if len(p.Projects) == 0 && p.Outside == "" && p.NotRanked == "" {
		b.WriteString("<p class=\"muted\">No sessions in this window.</p>\n")
	}
	byProject := make([][]ProjectSection, len(p.Projects))
	var rest []ProjectSection
	for _, s := range p.Checked {
		i := slices.IndexFunc(p.Projects, func(r ProjectRow) bool { return inside(s.Dir, r.Project) })
		if i < 0 {
			rest = append(rest, s)
			continue
		}
		byProject[i] = append(byProject[i], s)
	}
	unranked := false
	for i, r := range p.Projects {
		if !r.Ranked && !unranked {
			unranked = true
			fmt.Fprintf(&b, "<h2 class=\"group\">Too few sessions to rank (fewer than %d)</h2>\n", p.MinRanked)
		}
		writeProject(&b, r, byProject[i], p.Flags)
	}
	if len(rest) > 0 && len(p.Projects) > 0 {
		b.WriteString("<h2 class=\"group\">Fixes applied in other directories</h2>\n")
	}
	slices.SortStableFunc(rest, func(a, b ProjectSection) int {
		if a.rejected() != b.rejected() {
			if a.rejected() {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	for _, s := range rest {
		fmt.Fprintf(&b, "<h2>%s</h2>\n", text(s.Dir))
		writeChecked(&b, s)
		// Without a ranking this may well be a project of the window.
		if p.NotRanked != "" {
			writeRejected(&b, s, p.Flags)
		}
	}
	if p.Outside != "" {
		fmt.Fprintf(&b, "<h2 class=\"group\">Sessions in no project</h2>\n<p>%s</p>\n", text(p.Outside))
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

// projectsHead is what the projects page adds to a coach page's head: paths
// and tables that fit a phone.
const projectsHead = `<meta name="viewport" content="width=device-width,initial-scale=1">
<style>h2,p{overflow-wrap:anywhere}h2{margin:2rem 0 .3rem;font-size:1.2rem}h3{margin:1rem 0 .3rem;font-size:1rem}
h2.group{margin-top:2.5rem;border-top:1px solid #d0d5dd;padding-top:1rem;color:#667085}pre{overflow-wrap:anywhere}
.scroll{overflow-x:auto}.failed{color:#b42318}
@media(max-width:600px){td,th{font-size:12px;padding-right:.35rem}}</style>
`

// writeProject is one project of the window: its numbers, the first proposal,
// the fixes applied in it and the command that shows and saves the rest.
func writeProject(b *strings.Builder, r ProjectRow, checked []ProjectSection, flags string) {
	fmt.Fprintf(b, "<h2>%s</h2>\n<p><b>%.2f avoidable failures per session</b> &middot; %s &middot; %s, %d avoidable</p>\n",
		text(r.Project), r.AvoidablePerSession, plural(r.Sessions, "session", "sessions"),
		plural(r.Failures, "failed call", "failed calls"), r.Avoidable)
	switch {
	case !r.Found:
		b.WriteString("<p class=\"muted\">directory not found, nothing proposed</p>\n")
	case r.Error != "":
		fmt.Fprintf(b, "<p class=\"failed\">could not be read: %s</p>\n", text(r.Error))
	case r.Top == nil:
		b.WriteString("<p class=\"muted\">nothing new to propose</p>\n")
	default:
		t := r.Top
		fmt.Fprintf(b, "<h3>%s <span class=\"muted\">%s %s &middot; %s</span></h3>\n",
			text(t.Title), text(t.ID), text(t.Rule), text(t.Status))
		if t.Verdict != nil {
			fmt.Fprintf(b, "<p>Applied before, now %s: %s</p>\n", text(t.Verdict.Outcome), text(t.Verdict.Reason))
		}
		fmt.Fprintf(b, "<p>%s</p><pre>%s</pre>\n", text(t.Evidence.Summary()), html.EscapeString(t.Change))
		if r.Proposals > 1 {
			fmt.Fprintf(b, "<p class=\"muted\">%d more to propose</p>\n", r.Proposals-1)
		}
	}
	if len(checked) > 0 {
		b.WriteString("<h3>Applied fixes</h3>\n")
	}
	for _, s := range checked {
		if s.Dir != r.Project {
			fmt.Fprintf(b, "<p>In %s:</p>\n", text(s.Dir))
		}
		writeChecked(b, s)
		if s.Dir != r.Project {
			writeRejected(b, s, flags)
		}
	}
	if r.Found {
		b.WriteString("<p>See and save every proposal:</p>")
		writeCommand(b, r.Project, flags)
	}
}

// writeChecked is the verdict table of one directory, or why it has none.
func writeChecked(b *strings.Builder, s ProjectSection) {
	if len(s.Verdicts) > 0 {
		b.WriteString("<div class=\"scroll\">")
		writeVerdictTable(b, s.Verdicts)
		b.WriteString("</div>\n")
	}
	if s.NotJudged != "" {
		fmt.Fprintf(b, "<p class=\"muted\">%s</p>\n", text(s.NotJudged))
	}
}

// writeRejected is the command for a directory with a regressed or removed fix
// that has no section of its own to carry one.
func writeRejected(b *strings.Builder, s ProjectSection, flags string) {
	if s.rejected() {
		b.WriteString("<p>A fix here regressed or was removed. What the coach proposes now:</p>")
		writeCommand(b, s.Dir, flags)
	}
}

func writeCommand(b *strings.Builder, dir, flags string) {
	fmt.Fprintf(b, "<pre>%s</pre>\n", html.EscapeString("weekly-insights coach --project "+ShellQuote(dir)+flags))
}

// inside reports whether path is dir or in it. Both are cleaned already.
func inside(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// text is s for the page, with what does not print made visible.
func text(s string) string { return html.EscapeString(Printable(s)) }

// Printable is s with every byte of an unprintable or invalid character as a
// \ooo escape. Paths come from transcripts, and a raw control character could
// move the cursor, rewrite the terminal or break a column.
func Printable(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if unicode.IsPrint(r) && (r != utf8.RuneError || n > 1) {
			b.WriteString(s[i : i+n])
		} else {
			for _, c := range []byte(s[i : i+n]) {
				fmt.Fprintf(&b, `\%03o`, c)
			}
		}
		i += n
	}
	return b.String()
}

// ShellQuote quotes s as one word for any POSIX shell. A value Printable would
// change goes through printf as octal escapes: pasted raw, a control character
// reaches the terminal, not the quotes. The history character is escaped there
// too, since an interactive shell expands it inside double quotes. The
// substitution drops a trailing newline, which then names no directory and
// still runs nothing.
func ShellQuote(s string) string {
	if Printable(s) == s {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return `"$(printf '` + Printable(strings.NewReplacer(`\`, `\134`, "'", `\047`, "!", `\041`, "%", "%%").Replace(s)) + `')"`
}
