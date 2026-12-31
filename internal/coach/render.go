package coach

import (
	"fmt"
	"html"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
)

// Summary is one line of evidence: how often, in how many of how many
// sessions, and per window.
func (e Evidence) Summary() string {
	var weeks []string
	for _, w := range e.Weeks {
		if w.Rate != 0 {
			weeks = append(weeks, fmt.Sprintf("%s: %.2f/session", w.Window, w.Rate))
		} else {
			weeks = append(weeks, fmt.Sprintf("%s: %d", w.Window, w.Count))
		}
	}
	return fmt.Sprintf("rests on %d of %d sessions; %s", e.Sessions, e.Population, strings.Join(weeks, ", "))
}

// Text is the ranked list as the coach command prints it, with suppressed
// proposals counted on one line.
func Text(r Result, header string) string { return TextAll(r, header, false) }

// TextAll is Text that, with all, lists every suppressed proposal with its
// reason instead of counting them.
func TextAll(r Result, header string, all bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %d proposal(s)\n", header, len(r.Proposals))
	for i, p := range r.Proposals {
		fmt.Fprintf(&b, "\n%d. [%s] %s%s %s  (score %d, risk %s, %s)\n", i+1, p.ID, p.Rule, draftedTag(p), p.Title, p.Score, p.Risk, p.StatusText())
		fmt.Fprintf(&b, "   target:   %s\n   evidence: %s\n", targetLine(p), p.Evidence.Summary())
		if len(p.Evidence.SessionIDs) > 0 {
			fmt.Fprintf(&b, "   sessions: %s\n", strings.Join(p.Evidence.SessionIDs, ", "))
		}
		for _, q := range p.Evidence.Quotes {
			fmt.Fprintf(&b, "   quote:    %q\n", q)
		}
		if p.Verdict != nil {
			fmt.Fprintf(&b, "   verdict:  %s, %s\n", p.Verdict.Outcome, p.Verdict.Reason)
		}
		for _, c := range p.Next {
			fmt.Fprintf(&b, "   next:     %s\n", c)
		}
		if p.Learning != nil {
			fmt.Fprintf(&b, "   learned:  %s\n", p.Learning.Line())
		}
		writeChange(&b, p.words())
	}
	switch {
	case len(r.Suppressed) > 0 && all:
		b.WriteString("\nsuppressed:\n")
		for _, p := range r.Suppressed {
			fmt.Fprintf(&b, "- [%s] %s%s %s  (score %d, %s)\n", p.ID, p.Rule, draftedTag(p), p.Title, p.Score, p.Status)
			if p.Learning != nil {
				fmt.Fprintf(&b, "   learned:  %s\n", p.Learning.Line())
			}
		}
	case len(r.Suppressed) > 0:
		fmt.Fprintf(&b, "\n%d suppressed, see --all\n", len(r.Suppressed))
	}
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "\nnote: %s\n", n)
	}
	return b.String()
}

// targetLine is the target, with the file it names for a project proposal.
func targetLine(p Proposal) string {
	if p.Target == TargetProjectClaudeMD {
		return fmt.Sprintf("%s (%s)", p.Target, filepath.Join(p.Project, "CLAUDE.md"))
	}
	return p.Target
}

// HTML is the coach page of the week bundle.
func HTML(r Result, title string) string { return HTMLWith(r, nil, title) }

// HTMLWith is HTML with the applied fixes and their latest verdicts above the
// proposals.
func HTMLWith(r Result, verdicts []Verdict, title string) string {
	return HTMLWithStories(r, verdicts, title, nil)
}

// StoryLink is the story page of one fix, beside the coach page.
type StoryLink struct {
	ID, Title string
	// State is what the fix is now, as its story's head line says it.
	State string
	// Href is the page, relative to the coach page.
	Href string
}

// HTMLWithStories is HTMLWith with each fix linked to its story page. A fix
// in the table links from its name. A fix with a story and no row, a reverted
// one for example, is listed under the table, so its page can be reached too.
// A fix with no story has no link.
func HTMLWithStories(r Result, verdicts []Verdict, title string, stories []StoryLink) string {
	var b strings.Builder
	writeHead(&b, title, phoneHead)
	href := map[string]string{}
	for _, s := range stories {
		href[s.ID] = s.Href
	}
	var rest []StoryLink
	for _, s := range stories {
		if !slices.ContainsFunc(verdicts, func(v Verdict) bool { return v.ID == s.ID }) {
			rest = append(rest, s)
		}
	}
	if len(verdicts) > 0 || len(rest) > 0 {
		b.WriteString("<h2>Applied fixes</h2>")
		if len(verdicts) > 0 {
			writeVerdictTable(&b, verdicts, href)
		}
		if len(rest) > 0 {
			b.WriteString("<p>" + StoriesRestLabel + ": ")
			for i, s := range rest {
				if i > 0 {
					b.WriteString("; ")
				}
				name := s.Title
				if name == "" {
					name = s.ID
				}
				fmt.Fprintf(&b, "<a href=\"%s\">%s</a> <span class=\"muted\">%s, %s</span>",
					html.EscapeString(s.Href), text(name), text(s.ID), text(s.State))
			}
			b.WriteString("</p>\n")
		}
		b.WriteString("<h2>Proposals</h2>\n")
	}
	if len(r.Proposals) == 0 {
		b.WriteString("<p class=\"muted\">No proposals this window.</p>\n")
	}
	for i, p := range r.Proposals {
		fmt.Fprintf(&b, "<h2>%d. %s</h2><p class=\"muted\">%s &middot; %s &middot; target %s &middot; score %d &middot; risk %s &middot; %s</p>\n",
			i+1, html.EscapeString(p.Title), p.ID, p.Rule, p.Target, p.Score, html.EscapeString(p.Risk), p.StatusText())
		if p.Source == SourceModel {
			b.WriteString("<p><span class=\"badge\">model-drafted</span> " + DraftedLine + "</p>\n")
		}
		if p.Verdict != nil {
			fmt.Fprintf(&b, "<p>Applied before, now %s: %s</p>\n", p.Verdict.Outcome, html.EscapeString(p.Verdict.Reason))
		}
		writeNext(&b, p)
		if p.Learning != nil {
			fmt.Fprintf(&b, "<p class=\"learned\">learned: %s</p>\n", html.EscapeString(p.Learning.Line()))
		}
		fmt.Fprintf(&b, "<p>%s</p><pre>%s</pre>\n", html.EscapeString(p.Evidence.Summary()), html.EscapeString(p.words()))
	}
	if len(r.Suppressed) > 0 {
		fmt.Fprintf(&b, "<details><summary>%d suppressed, still applyable by ID</summary>\n", len(r.Suppressed))
		for _, p := range r.Suppressed {
			fmt.Fprintf(&b, "<p><b>%s</b> <span class=\"muted\">%s &middot; %s &middot; score %d &middot; %s</span></p>\n",
				html.EscapeString(p.Title), p.ID, p.Rule, p.Score, p.Status)
			if p.Learning != nil {
				fmt.Fprintf(&b, "<p class=\"learned\">learned: %s</p>\n", html.EscapeString(p.Learning.Line()))
			}
		}
		b.WriteString("</details>\n")
	}
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "<p class=\"muted\">note: %s</p>\n", html.EscapeString(n))
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

// writeNext is the commands for a fix that is still in the file.
func writeNext(b *strings.Builder, p Proposal) {
	if len(p.Next) > 0 {
		fmt.Fprintf(b, "<pre>%s</pre>\n", html.EscapeString(strings.Join(p.Next, "\n")))
	}
}

// phoneHead makes the tables of a coach page fit a phone.
const phoneHead = `<meta name="viewport" content="width=device-width,initial-scale=1">
<style>pre{overflow-wrap:anywhere}.scroll{overflow-x:auto}
@media(max-width:600px){td,th{font-size:12px;padding-right:.35rem}}</style>
`

// writeHead opens a coach page: the document head, its style, extra markup at
// the end of the head, and the title.
func writeHead(b *strings.Builder, title, extra string) {
	t := html.EscapeString(title)
	fmt.Fprintf(b, `<!doctype html><html><head><meta charset="utf-8"><title>%s</title>
<style>body{font:15px/1.5 system-ui,sans-serif;max-width:52rem;margin:2rem auto;padding:0 1rem}
pre{background:#f2f4f7;padding:.5rem;white-space:pre-wrap}td,th{padding:.2rem .6rem .2rem 0;text-align:left;vertical-align:top}.muted{color:#667085}
.badge{background:#fef0c7;color:#93370d;border-radius:.3rem;padding:0 .4rem;font-size:13px}</style>
%s</head><body><h1>%s</h1>
`, t, extra, t)
}

// StoriesRestLabel opens the list of fixes that have a story page and no row
// in the table of verdicts.
const StoriesRestLabel = "Not checked this week, each with its story"

// writeVerdictTable is the applied fixes and their verdicts, one row each. A
// fix whose ID has an entry in href links to it from its name.
func writeVerdictTable(b *strings.Builder, verdicts []Verdict, href map[string]string) {
	b.WriteString("<div class=\"scroll\"><table><tr><th>Fix</th><th>Applied</th><th>Before</th><th>After</th><th>Verdict</th><th>Why</th></tr>\n")
	for _, v := range verdicts {
		name := v.Title
		if name == "" {
			name = v.ID
		}
		badge := ""
		if v.Rule == RuleDrafted {
			badge = ` <span class="badge">model-drafted</span>`
		}
		why := html.EscapeString(v.Reason)
		for _, e := range v.Earlier {
			why += "<br><span class=\"muted\">" + html.EscapeString(e.earlierText()) + "</span>"
		}
		shown := html.EscapeString(name)
		if h := href[v.ID]; h != "" {
			shown = "<a href=\"" + html.EscapeString(h) + "\">" + shown + "</a>"
		}
		fmt.Fprintf(b, "<tr><td>%s <span class=\"muted\">%s %s</span>%s</td><td>%s</td><td>%s</td><td>%s</td><td class=\"verdict\">%s</td><td>%s</td></tr>\n",
			shown, html.EscapeString(v.ID), html.EscapeString(v.Rule), badge, v.sinceText(), v.beforeText(), v.afterText(),
			v.Outcome, why)
	}
	b.WriteString("</table></div>\n")
}

// DraftedLine is what the coach page says beside a drafted proposal.
const DraftedLine = "Drafted by your own Claude Code from the counts above; review the wording before applying"

// draftedTag labels a model-drafted proposal in text output.
func draftedTag(p Proposal) string {
	if p.Source == SourceModel {
		return " [model-drafted]"
	}
	return ""
}

// CheckText is the verdict table coach check prints.
func CheckText(vs []Verdict) string {
	if len(vs) == 0 {
		return "no applied fixes to check\n"
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tRULE\tAPPLIED\tWEEKS\tPRESENT\tBEFORE\tAFTER\tOUTCOME\tREASON")
	for _, v := range vs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%t\t%s\t%s\t%s\t%s\n", v.ID, v.Rule, v.sinceText(),
			v.Weeks, v.Present, v.beforeText(), v.afterText(), v.Outcome, v.Reason)
	}
	tw.Flush()
	for _, v := range vs {
		for _, e := range v.Earlier {
			fmt.Fprintf(&b, "%s  %s\n", v.ID, e.earlierText())
		}
	}
	return b.String()
}

// sinceText is the day the words judged were written.
func (v Verdict) sinceText() string {
	day := v.AppliedAt.Format("2006-01-02")
	if v.Reworded {
		return "reworded " + day
	}
	return day
}

func (v Verdict) beforeText() string {
	if v.Before == nil {
		return "-"
	}
	return v.value(*v.Before)
}

func (v Verdict) afterText() string {
	var parts []string
	for _, w := range v.After {
		parts = append(parts, v.afterValue(w))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ",")
}

// afterValue is one window of After as shown: its count, or what stands in
// its place when the window was not counted whole.
func (v Verdict) afterValue(w WeekCount) string {
	if i := slices.IndexFunc(v.Incomplete, func(in Incomplete) bool { return in.Window == w.Window }); i >= 0 {
		switch in := v.Incomplete[i]; {
		case in.Gap != "":
			// Part of a project's window is gone, so the number is no count.
			return in.Gap
		case in.Read == 0:
			// Nothing was read, so the 0 is no count.
			return "-"
		}
	}
	return v.value(w)
}

func (v Verdict) value(w WeekCount) string {
	if comparesRates(v.Rule, v.Metric) {
		return num(w.Rate)
	}
	return fmt.Sprint(w.Count)
}
