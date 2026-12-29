package report

import (
	"fmt"
	"strconv"
	"strings"
)

// NoWeekSaved is every cell but the first of a row that stands for weeks nobody
// saved.
const NoWeekSaved = "no week saved"

// ProjectWeek is one line of a project's history, each cell as it is printed.
// Week is the label of a saved week, or the first and last day of a stretch
// that was not saved.
type ProjectWeek struct {
	Week, Sessions, Read, Failed, Avoidable, Rate string
}

// ProjectHistory is one project over every saved week, oldest first. The rows
// come from the command, which read them from the saved weeks: nothing here
// touches the disk.
type ProjectHistory struct {
	Project string // its path, printable
	Weeks   []ProjectWeek
	// LeftOut is how many saved windows have another length than the weeks.
	LeftOut int
}

var projectWeekColumns = []string{"Week", "Sessions", "Transcripts read", "Failed calls", "Avoidable", "Avoidable per session"}

func (w ProjectWeek) cells() []string {
	return []string{w.Week, w.Sessions, w.Read, w.Failed, w.Avoidable, w.Rate}
}

const projectWeeksNote = "Avoidable per session counts only the sessions whose transcript was read, and needs 3 of them. " +
	"Each row is one saved week. Weeks that overlap share sessions, so no total is given."

// saved is how many rows are weeks somebody saved.
func (h ProjectHistory) saved() int {
	n := 0
	for _, w := range h.Weeks {
		if w.Sessions != NoWeekSaved {
			n++
		}
	}
	return n
}

func (h ProjectHistory) summary() string {
	return fmt.Sprintf("%s, oldest first.", plural(h.saved(), "saved week"))
}

func (h ProjectHistory) leftOut() string {
	if h.LeftOut == 1 {
		return "1 saved window of another length is left out."
	}
	return fmt.Sprintf("%d saved windows of another length are left out.", h.LeftOut)
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// ProjectWeeks renders the history as text.
func ProjectWeeks(h ProjectHistory) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s); b.WriteByte('\n') }
	line("# Project by week: " + h.Project)
	line("")
	line(h.summary())
	if h.LeftOut > 0 {
		line(h.leftOut())
	}
	line("")
	line("| " + strings.Join(projectWeekColumns, " | ") + " |")
	line("|---" + strings.Repeat("|---:", len(projectWeekColumns)-1) + "|")
	for _, w := range h.Weeks {
		line("| " + strings.Join(escapePipes(w.cells()), " | ") + " |")
	}
	line("")
	line("_" + projectWeeksNote + "_")
	return b.String()
}

// projectWeeksCSS lets a long path wrap, so that the page does not scroll
// sideways on a phone.
const projectWeeksCSS = `
.project-path { overflow-wrap: anywhere; }
`

// ProjectWeeksHTML renders the history as one standalone page: two charts and
// the table of ProjectWeeks.
func ProjectWeeksHTML(h ProjectHistory) string {
	var b strings.Builder
	pageOpen(&b, "Project by week", projectsCSS+projectWeeksCSS)
	b.WriteString("<h1>Project by week</h1>\n")
	fmt.Fprintf(&b, "<div class=\"subtitle\"><code class=\"project-path\">%s</code><br>%s</div>\n", esc(h.Project), esc(h.summary()))
	if h.LeftOut > 0 {
		fmt.Fprintf(&b, "<p class=\"section-intro\">%s</p>\n", esc(h.leftOut()))
	}

	fmt.Fprintf(&b, "<p class=\"section-intro\">%s</p>\n", projectChartsNote)
	writeProjectCharts(&b, h)
	fmt.Fprintf(&b, "<h2 id=\"weeks\">Weeks</h2>\n<p class=\"section-intro\">%s</p>\n", projectWeeksNote)
	writeProjectTable(&b, h)
	pageClose(&b)
	return b.String()
}

const projectChartsNote = "One point per saved week, oldest first. The dashed line is the mean of the four weeks before the latest. A gap is a week with no number: the table says why."

// writeProjectCharts is the two charts of a history: the sessions and the rate.
func writeProjectCharts(b *strings.Builder, h ProjectHistory) {
	weeks := make([]string, len(h.Weeks))
	sessions, rates := make([]point, len(h.Weeks)), make([]point, len(h.Weeks))
	for i, w := range h.Weeks {
		weeks[i] = shortDate(w.Week)
		sessions[i], rates[i] = cellPoint(w.Sessions), cellPoint(w.Rate)
	}
	b.WriteString("<div class=\"charts-row\">\n")
	for _, c := range []struct {
		label string
		pts   []point
	}{{"Sessions", sessions}, {"Avoidable failed calls per session", rates}} {
		fmt.Fprintf(b, "<div class=\"chart-card\"><div class=\"chart-title\">%s</div>\n%s\n</div>\n",
			esc(c.label), lineChart([]series{{name: c.label, points: c.pts}}, chartOpts{title: c.label, weeks: weeks}))
	}
	b.WriteString("</div>\n")
}

// writeProjectTable is the table of a history, one row per week.
func writeProjectTable(b *strings.Builder, h ProjectHistory) {
	b.WriteString("<table class=\"projects\">\n<thead><tr>")
	for _, c := range projectWeekColumns {
		fmt.Fprintf(b, "<th>%s</th>", c)
	}
	b.WriteString("</tr></thead>\n<tbody>\n")
	for _, w := range h.Weeks {
		b.WriteString("<tr>")
		for i, c := range w.cells() {
			fmt.Fprintf(b, "<td data-label=\"%s\">%s</td>", projectWeekColumns[i], esc(c))
		}
		b.WriteString("</tr>\n")
	}
	b.WriteString("</tbody>\n</table>\n")
}

// ProjectWeeksSection is the charts and the table of ProjectWeeksHTML without
// a page around them, for a page that shows several projects. That page needs
// ProjectWeeksSectionCSS in its head, and says ProjectWeeksSectionNote once.
func ProjectWeeksSection(h ProjectHistory) string {
	var b strings.Builder
	writeProjectCharts(&b, h)
	writeProjectTable(&b, h)
	return b.String()
}

// ProjectWeeksSectionNote is what the charts and the rate of a section mean.
const ProjectWeeksSectionNote = projectChartsNote + " " + projectWeeksNote

// ProjectWeeksSectionCSS is the rules of the stylesheet a section uses. On a
// phone the charts stack and each row of the table is a card, so the page does
// not scroll sideways.
const ProjectWeeksSectionCSS = `
.charts-row { display: grid; grid-template-columns: 1fr 1fr; gap: 24px; margin: 16px 0; }
.chart-card { background: white; border: 1px solid #e2e8f0; border-radius: 8px; padding: 16px; min-width: 0; }
.chart-title { font-size: 12px; font-weight: 600; color: #64748b; text-transform: uppercase; margin-bottom: 12px; }
.line-chart { display: block; width: 100%; height: auto; }
@media (max-width: 640px) { .charts-row { grid-template-columns: 1fr; } }
` + projectsCSS

// cellPoint is the point of a cell of the table. A chart has a point only where
// the table has a number, so a word is a gap and never a 0.
func cellPoint(cell string) point {
	v, err := strconv.ParseFloat(cell, 64)
	return point{v: v, ok: err == nil}
}
