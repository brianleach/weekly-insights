package report

import (
	"fmt"
	"strings"
)

// StoryPoint is the value at one slot of a story chart. OK is false where the
// slot has no number, which draws as a gap and never as a 0.
type StoryPoint struct {
	Value float64
	OK    bool
}

// StoryMark is a dashed vertical line at a slot, with its label.
type StoryMark struct {
	Slot  int
	Label string
}

// StoryPage is one fix's story as a standalone page: a chart of its life and
// the text below it.
type StoryPage struct {
	// ID is the fix, and Project its project directory, or empty.
	ID, Project string
	// Text is the story as the terminal prints it, shown as it is.
	Text string
	// Slots are the chart's x positions, oldest first, one label each. Points
	// has one value per slot.
	Slots  []string
	Points []StoryPoint
	Marks  []StoryMark
	// BackHref and BackText are a link to the page this one is reached from,
	// or empty for a page that stands alone.
	BackHref, BackText string
}

const (
	storySeries = "number at each check"
	storyTitle  = "One fix, week by week"
	// markChar is the width a label's character is taken to have, to tell
	// whether two labels would meet. The font is the reader's, so it is a guess
	// on the wide side.
	markChar = 6.5
	markRow  = 12
)

// StoryNote is what the story chart's marks and gaps mean.
const StoryNote = "One slot per line of the story below, oldest first. The line joins the numbers of the checks, each the count or rate of the latest window that check judged. A gap is a slot with no number: a line that is no check, or a check whose window had a word in place of a number. A dashed line stands where the fix was applied, reworded or reverted."

// StoryChart is the chart of one fix's story as inline SVG: a line through the
// slots that have a value, and a dashed vertical mark with its label at each
// mark's slot. It is lineChart's markup with two things of its own. The line
// is the second series behind an empty one, because lineChart draws a mean of
// the latest four weeks for the first and a story's slots are not weeks. And
// the labels of the marks are written here, on rows, because lineChart stacks
// only labels of the same slot and a story has marks side by side. A label
// that lies over another mark's line keeps a rim of the background color, so
// it stays readable.
func StoryChart(slots []string, points []StoryPoint, marks []StoryMark) string {
	n := len(slots)
	pts := make([]point, n)
	for i := range pts {
		if i < len(points) {
			pts[i] = point{v: points[i].Value, ok: points[i].OK}
		}
	}
	var lines []mark
	for _, m := range marks {
		if m.Slot >= 0 && m.Slot < n {
			lines = append(lines, mark{index: m.Slot})
		}
	}
	svg := lineChart([]series{{}, {name: storySeries, points: pts}}, chartOpts{title: storyTitle, weeks: slots, marks: lines})
	svg = strings.Replace(svg, "<desc>"+esc(describe(nil, chartOpts{}, 0, false))+"</desc>", "<desc>"+esc(storyDesc(slots, pts, marks))+"</desc>", 1)

	var b strings.Builder
	// The right end of the label last put on each row.
	type span struct{ from, to float64 }
	var rows [][]span
	for _, m := range marks {
		if m.Slot < 0 || m.Slot >= n {
			continue
		}
		mx := padL + plotW/2.0
		if n > 1 {
			mx = padL + plotW*float64(m.Slot)/float64(n-1)
		}
		width := markChar * float64(len([]rune(m.Label)))
		s, tx, anchor := span{mx + 4, mx + 4 + width}, mx+4, "start"
		if mx > padL+plotW/2.0 {
			s, tx, anchor = span{mx - 4 - width, mx - 4}, mx-4, "end"
		}
		row := 0
		for ; row < len(rows); row++ {
			free := true
			for _, o := range rows[row] {
				if s.from < o.to+markChar && o.from < s.to+markChar {
					free = false
				}
			}
			if free {
				break
			}
		}
		if row == len(rows) {
			rows = append(rows, nil)
		}
		rows[row] = append(rows[row], s)
		fmt.Fprintf(&b, "<text x=\"%s\" y=\"%d\" text-anchor=\"%s\" style=\"font-size:11px;fill:var(--wi-mark,#dc2626);paint-order:stroke;stroke:var(--wi-bg,#ffffff);stroke-width:3\">%s</text>\n",
			f1(tx), padT-8+markRow*row, anchor, esc(m.Label))
	}
	return strings.TrimSuffix(svg, "</svg>") + b.String() + "</svg>"
}

// storyDesc is the chart's text alternative: every slot with what stands
// there.
func storyDesc(slots []string, pts []point, marks []StoryMark) string {
	var parts []string
	for i, s := range slots {
		var at []string
		for _, m := range marks {
			if m.Slot == i {
				at = append(at, m.Label)
			}
		}
		if pts[i].ok {
			at = append(at, fmtOpt(pts[i].v, true, ""))
		}
		if len(at) > 0 {
			parts = append(parts, s+": "+strings.Join(at, ", "))
		}
	}
	if len(parts) == 0 {
		return "Nothing to chart."
	}
	return strings.Join(parts, "; ") + "."
}

// storyCSS lets the story's long lines and a long path wrap, so that the page
// does not scroll sideways on a phone.
const storyCSS = `
.chart-card { min-width: 0; margin: 16px 0 24px; }
.project-path { overflow-wrap: anywhere; }
.story { font-family: monospace; font-size: 12px; background: white; border: 1px solid #e2e8f0; border-radius: 8px; padding: 16px; white-space: pre-wrap; overflow-wrap: anywhere; color: #0f172a; }
`

// StoryHTML renders one fix's story as one standalone page: the chart, then
// the text. The same page always gives the same bytes.
func StoryHTML(p StoryPage) string {
	var b strings.Builder
	pageOpen(&b, storyTitle, storyCSS)
	fmt.Fprintf(&b, "<h1>%s</h1>\n", storyTitle)
	fmt.Fprintf(&b, "<div class=\"subtitle\">fix <code>%s</code>", esc(p.ID))
	if p.Project != "" {
		fmt.Fprintf(&b, "<br>project <code class=\"project-path\">%s</code>", esc(p.Project))
	}
	b.WriteString("</div>\n")
	if p.BackHref != "" {
		fmt.Fprintf(&b, "<p class=\"back\"><a href=\"%s\">%s</a></p>\n", esc(p.BackHref), esc(p.BackText))
	}
	fmt.Fprintf(&b, "<p class=\"section-intro\">%s</p>\n", StoryNote)
	fmt.Fprintf(&b, "<div class=\"chart-card\"><div class=\"chart-title\">%s</div>\n%s\n</div>\n",
		esc(storySeries), StoryChart(p.Slots, p.Points, p.Marks))
	fmt.Fprintf(&b, "<h2 id=\"story\">The story</h2>\n<pre class=\"story\">%s</pre>\n", esc(p.Text))
	pageClose(&b)
	return b.String()
}
