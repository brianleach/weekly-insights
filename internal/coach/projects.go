package coach

import (
	"fmt"
	"html"
	"slices"
	"strings"
	"unicode"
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

// ProjectSection is one project on the projects page: its verdicts, or why
// there are none.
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

// ProjectsHTML is the projects page of the week bundle: one section per
// project, those with a regressed or removed fix first, then by path.
func ProjectsHTML(sections []ProjectSection, title string) string {
	sections = slices.Clone(sections)
	slices.SortFunc(sections, func(a, b ProjectSection) int {
		if a.rejected() != b.rejected() {
			if a.rejected() {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	var b strings.Builder
	writePageHead(&b, title)
	for _, s := range sections {
		fmt.Fprintf(&b, "<h2>%s</h2>\n", html.EscapeString(s.Dir))
		if len(s.Verdicts) > 0 {
			writeVerdictTable(&b, s.Verdicts)
			b.WriteString("\n")
		}
		if s.NotJudged != "" {
			fmt.Fprintf(&b, "<p class=\"muted\">%s</p>\n", html.EscapeString(s.NotJudged))
		}
		if s.rejected() {
			fmt.Fprintf(&b, "<p>A fix here regressed or was removed. What the coach proposes now:</p><pre>%s</pre>\n",
				html.EscapeString("weekly-insights coach --project "+shellQuote(s.Dir)))
		}
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

// shellQuote quotes s as one word for any POSIX shell. A character that does
// not print goes through printf as an octal escape: pasted raw, a control
// character reaches the terminal, not the quotes. The substitution drops a
// trailing newline, which then names no directory and still runs nothing.
func shellQuote(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case !unicode.IsPrint(r) || r == '\'' || r == '\\':
			for _, c := range []byte(string(r)) {
				fmt.Fprintf(&b, `\%03o`, c)
			}
		case r == '%':
			b.WriteString("%%")
		default:
			b.WriteRune(r)
		}
	}
	return `"$(printf '` + b.String() + `')"`
}
