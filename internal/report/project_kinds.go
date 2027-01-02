package report

import (
	"fmt"
	"strings"
)

// ProjectKind is one kind of thing that went wrong in a project, each cell as it
// is printed.
type ProjectKind struct {
	Kind, Words, Latest, Before, Highest, Weeks string
	// Rates is the rate in each row of ProjectHistory.Weeks, or the word for why
	// there is none.
	Rates []string
}

var kindColumns = []string{"Kind", "What Claude did", "Latest", "Week before", "Highest", "Weeks with it"}

func (k ProjectKind) cells() []string {
	return []string{k.Kind, k.Words, k.Latest, k.Before, k.Highest, k.Weeks}
}

// KindTable is the kinds of one sort, in the order they are printed. Read says
// whether any week could be read for it.
type KindTable struct {
	Rows []ProjectKind
	Read bool
}

// empty is the sentence in place of a table without rows.
func (t KindTable) empty() string {
	if !t.Read {
		return "No week could be read."
	}
	return "None in the weeks that could be read."
}

// ProjectKinds is what went wrong in the project of a history. Latest and
// Before are the labels of the newest saved week and of the saved week before
// it, which is empty when there is none.
type ProjectKinds struct {
	ProjectHistory
	Latest, Before  string
	Calls, Friction KindTable
	// MixedSources says that the facets of the weeks are from more than one
	// source.
	MixedSources bool
	Coach        string // the command that proposes fixes
}

const (
	twoSources       = "The facets of these weeks are from more than one source, and two sources do not label friction alike, "
	mixedSourcesNote = twoSources + "so a difference between weeks may come from that."
	kindsNote        = "1.50 (6 in 4) is 6 in 4 sessions, 1.50 per session. Calls are counted in the sessions whose transcript was read, " +
		"friction in those with facets, and a rate needs 3 of them. Weeks that overlap share sessions, so nothing is added up over weeks."
)

func (k ProjectKinds) weeksLine() string { return weeksLine(k.saved(), k.Latest, k.Before) }

func weeksLine(saved int, latest, before string) string {
	s := fmt.Sprintf("%s. The latest is %s", plural(saved, "saved week"), latest)
	if before != "" {
		s += ", the saved week before it " + before
	}
	return s + "."
}

// mixedFriction says whether the friction table needs the note about sources.
func (k ProjectKinds) mixedFriction() bool { return k.MixedSources && len(k.Friction.Rows) > 0 }

// Kinds renders what went wrong in a project as text.
func Kinds(k ProjectKinds) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s); b.WriteByte('\n') }
	table := func(t KindTable) {
		line("")
		if len(t.Rows) == 0 {
			line(t.empty())
		} else {
			line("| " + strings.Join(kindColumns, " | ") + " |")
			line("|---|---|" + strings.Repeat("---:|", len(kindColumns)-2))
			for _, r := range t.Rows {
				line("| " + strings.Join(escapePipes(r.cells()), " | ") + " |")
			}
		}
		line("")
	}
	line("# What goes wrong: " + k.Project)
	line("")
	line(k.weeksLine())
	if k.LeftOut > 0 {
		line(k.leftOut())
	}
	line("")
	line("## Avoidable failed calls")
	table(k.Calls)
	line("## Friction")
	table(k.Friction)
	if k.mixedFriction() {
		line("_" + mixedSourcesNote + "_")
		line("")
	}
	line("_" + kindsNote + "_")
	line("")
	line("For proposed fixes, from the sessions still on disk: " + k.Coach)
	return b.String()
}

// How many kinds of each table have a chart, the first ones with a rate.
const (
	callCharts     = 4
	frictionCharts = 2
)

// KindsSection is what went wrong in a project as a part of its section on a
// page that shows several: the cells of Kinds, and a chart of the first kinds
// over every saved week. That page needs ProjectWeeksSectionCSS and
// KindsSectionCSS in its head, and says KindsSectionNote once.
func KindsSection(k ProjectKinds) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<p>%s</p>\n<h3>Avoidable failed calls by kind</h3>\n", esc(k.weeksLine()))
	writeKinds(&b, k.Calls, k.Weeks, callCharts)
	b.WriteString("<h3>Friction by kind</h3>\n")
	writeKinds(&b, k.Friction, k.Weeks, frictionCharts)
	if k.mixedFriction() {
		fmt.Fprintf(&b, "<p class=\"muted\">%s</p>\n", mixedSourcesNote)
	}
	return b.String()
}

// writeKinds is the charts of the first kinds of t, then all of t.
func writeKinds(b *strings.Builder, t KindTable, history []ProjectWeek, charts int) {
	if len(t.Rows) == 0 {
		fmt.Fprintf(b, "<p>%s</p>\n", t.empty())
		return
	}
	weeks := make([]string, len(history))
	for i, w := range history {
		weeks[i] = shortDate(w.Week)
	}
	var cards strings.Builder
	for _, r := range t.Rows {
		pts := make([]point, len(r.Rates))
		for i, c := range r.Rates {
			pts[i] = cellPoint(c)
		}
		if _, _, rated := valueRange([]series{{points: pts}}); !rated || charts == 0 {
			continue
		}
		charts--
		name := r.Kind + ": " + r.Words
		title := name + ", per session"
		fmt.Fprintf(&cards, "<div class=\"chart-card\"><div class=\"chart-title kind-title\">%s</div>\n%s\n</div>\n",
			esc(name), lineChart([]series{{name: title, points: pts}}, chartOpts{title: title, weeks: weeks}))
	}
	if cards.Len() > 0 {
		fmt.Fprintf(b, "<div class=\"charts-row\">\n%s</div>\n", cards.String())
	}

	b.WriteString("<table class=\"projects kinds\">\n<thead><tr>")
	for _, c := range kindColumns {
		fmt.Fprintf(b, "<th>%s</th>", c)
	}
	b.WriteString("</tr></thead>\n<tbody>\n")
	for _, r := range t.Rows {
		b.WriteString("<tr>")
		for i, c := range r.cells() {
			fmt.Fprintf(b, "<td data-label=\"%s\">%s</td>", kindColumns[i], esc(c))
		}
		b.WriteString("</tr>\n")
	}
	b.WriteString("</tbody>\n</table>\n")
}

// KindsSectionNote is what the cells and the charts of a KindsSection mean.
const KindsSectionNote = "In a table of kinds, " + kindsNote + " Each chart has its own scale. " +
	"The charts of kinds show the first ones with a rate, and the table under them has all of them. " +
	"A chart of friction also has a gap where no session had facets."

// KindsSectionCSS is what a KindsSection needs beside ProjectWeeksSectionCSS:
// the words of a kind wrap and leave room for its name, which has no space to
// break at, and the title of its chart is not in capitals.
const KindsSectionCSS = `
.kinds th:nth-child(2), .kinds td:nth-child(2) { text-align: left; white-space: normal; }
.kinds td:first-child { min-width: 9.5rem; }
.kind-title { text-transform: none; overflow-wrap: anywhere; }
`
