package report

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// storySlots is a story of seven slots: applied, two checks, a check with a
// word in place of its number, reworded and reverted side by side, and a last
// check.
func storySlots() ([]string, []StoryPoint, []StoryMark) {
	slots := []string{"2099-01-12", "2099-01-18", "2099-01-25", "2099-02-01", "2099-02-03", "2099-02-10", "2099-03-01"}
	points := []StoryPoint{{}, {Value: 3, OK: true}, {Value: 4, OK: true}, {}, {}, {}, {Value: 0, OK: true}}
	marks := []StoryMark{{Slot: 0, Label: "applied, from 2099-01-11"}, {Slot: 4, Label: "reworded"}, {Slot: 5, Label: "reverted"}}
	return slots, points, marks
}

var (
	storyCircle = regexp.MustCompile(`<circle [^>]*><title>([^<]*)</title></circle>`)
	storyLabel  = regexp.MustCompile(`<text x="[^"]*" y="(\d+)" text-anchor="[a-z]+" style="font-size:11px;fill:var\(--wi-mark,#dc2626\);[^"]*">([^<]+)</text>`)
)

func TestStoryChartGolden(t *testing.T) {
	got := StoryChart(storySlots())
	path := filepath.Join("testdata", "storychart.golden.svg")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("chart differs from %s; rerun with -update if the change is intended\n%s", path, got)
	}
	if again := StoryChart(storySlots()); again != got {
		t.Error("the same story gave different bytes")
	}
}

// TestStoryChartGapNeverZero: a slot without a number has no point, and the
// line ends there instead of passing through a 0.
func TestStoryChartGapNeverZero(t *testing.T) {
	got := StoryChart(storySlots())
	var titles []string
	for _, m := range storyCircle.FindAllStringSubmatch(got, -1) {
		titles = append(titles, m[1])
	}
	if want := "2099-01-18: 3|2099-01-25: 4|2099-03-01: 0"; strings.Join(titles, "|") != want {
		t.Errorf("points: %q", titles)
	}
	// The two checks side by side are one line, and the last stands alone:
	// nothing joins it across the gap.
	if n := strings.Count(got, "<polyline"); n != 1 {
		t.Errorf("%d lines, want the one of the first two checks:\n%s", n, got)
	}
	for _, not := range []string{"4-wk mean", "n/a"} {
		if strings.Contains(got, not) {
			t.Errorf("a story chart says %q:\n%s", not, got)
		}
	}
	// Fewer points than slots are gaps too.
	short := StoryChart([]string{"a", "b", "c"}, []StoryPoint{{Value: 2, OK: true}}, nil)
	if n := len(storyCircle.FindAllString(short, -1)); n != 1 {
		t.Errorf("%d points for one value", n)
	}
}

// TestStoryChartMarks: one dashed line and one label for each mark inside the
// slots, none for a mark outside them, and labels that would meet stand on
// different rows.
func TestStoryChartMarks(t *testing.T) {
	slots, points, marks := storySlots()
	marks = append(marks, StoryMark{Slot: 6, Label: "applied, from 2099-02-22"}, StoryMark{Slot: 7, Label: "outside"}, StoryMark{Slot: -1, Label: "before"})
	got := StoryChart(slots, points, marks)
	if n := strings.Count(got, `stroke-dasharray="2 3"`); n != 4 {
		t.Errorf("%d dashed lines for four marks", n)
	}
	labels := storyLabel.FindAllStringSubmatch(got, -1)
	if len(labels) != 4 {
		t.Fatalf("labels: %q", labels)
	}
	row := map[string]string{}
	for _, l := range labels {
		row[l[2]] = l[1]
	}
	if row["applied, from 2099-01-11"] != "14" || row["reworded"] != "14" || row["reverted"] != "14" ||
		row["applied, from 2099-02-22"] != "26" {
		t.Errorf("rows: %v", row)
	}
	if strings.Contains(got, "outside") || strings.Contains(got, "before") {
		t.Errorf("a mark outside the slots is drawn:\n%s", got)
	}
	if none := StoryChart(slots, points, nil); strings.Contains(none, "--wi-mark") || strings.Contains(none, "stroke-dasharray") {
		t.Errorf("a chart without marks has one:\n%s", none)
	}
}

func TestStoryChartDescribes(t *testing.T) {
	got := StoryChart(storySlots())
	want := "<desc>2099-01-12: applied, from 2099-01-11; 2099-01-18: 3; 2099-01-25: 4; 2099-02-03: reworded; 2099-02-10: reverted; 2099-03-01: 0.</desc>"
	if !strings.Contains(got, want) {
		t.Errorf("description:\n%s", got)
	}
	if empty := StoryChart(nil, nil, nil); !strings.Contains(empty, "<desc>Nothing to chart.</desc>") {
		t.Errorf("empty chart:\n%s", empty)
	}
}

// TestStoryHTML: the page is whole on its own, holds the text as it is and
// names the project only when there is one.
func TestStoryHTML(t *testing.T) {
	slots, points, marks := storySlots()
	text := "abc  R3  <Read> & edit\napplied 2099-01-12\n"
	p := StoryPage{ID: "abc", Text: text, Slots: slots, Points: points, Marks: marks}
	got := StoryHTML(p)
	if !strings.Contains(got, `<pre class="story">`+esc(text)+"</pre>") {
		t.Errorf("the text is not on the page as it is:\n%s", got)
	}
	for _, not := range []string{"<script", "<link", "http://", "https://", "@import", "url(", "project <code"} {
		if strings.Contains(strings.ReplaceAll(got, `xmlns="http://www.w3.org/2000/svg"`, ""), not) {
			t.Errorf("the page holds %q", not)
		}
	}
	p.Project = "/work/<demo>"
	if with := StoryHTML(p); !strings.Contains(with, `project <code class="project-path">/work/&lt;demo&gt;</code>`) {
		t.Errorf("the page does not name the project:\n%s", with)
	}
	if StoryHTML(p) != StoryHTML(p) {
		t.Error("the same page gave different bytes")
	}
}
