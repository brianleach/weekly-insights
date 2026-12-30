package main

import (
	"html"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/report"
)

var (
	pagePre    = regexp.MustCompile(`(?s)<pre class="story">(.*)</pre>`)
	pageCircle = regexp.MustCompile(`<circle [^>]*><title>([^<]*)</title></circle>`)
)

// pageText is the story text a page holds, as the terminal would print it.
func pageText(t *testing.T, page string) string {
	t.Helper()
	m := pagePre.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("the page has no story text:\n%s", page)
	}
	return html.UnescapeString(m[1])
}

// pagePoints is the points of a page's chart, each as "slot: value".
func pagePoints(page string) []string {
	var points []string
	for _, m := range pageCircle.FindAllStringSubmatch(page, -1) {
		points = append(points, m[1])
	}
	return points
}

// storyOf is the story the command builds for a fix of storyFixture.
func storyOf(t *testing.T, home, project, id string) coach.Story {
	t.Helper()
	recs, vs, proposed, err := historyParts(filepath.Join(home, "claude-weekly-insights"), project)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := coach.BuildStory(recs, vs, proposed, id)
	if !ok {
		t.Fatalf("no story for %s", id)
	}
	return s
}

// TestCoachHistoryHTML: the page of a fix that was reworded, reverted and
// applied again holds the text of coach history <id> as it is, is the same
// bytes twice, and writes nothing. Flags may stand on either side of the ID.
func TestCoachHistoryHTML(t *testing.T) {
	home := storyFixture(t)
	before := lstree(t, home)
	text, err := storyRun(storyFix)
	if err != nil {
		t.Fatal(err)
	}
	page, err := storyRun(storyFix, "--html")
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "history-id.html", page)
	if got := pageText(t, page); got != text {
		t.Errorf("the page's text is not what coach history <id> prints:\n%s", got)
	}
	if again, err := storyRun("--html", storyFix); err != nil || again != page {
		t.Errorf("the same story gave another page: %v", err)
	}
	for _, not := range []string{"<script", "<link", "https://", "@import", "url(", "4-wk mean"} {
		if strings.Contains(page, not) {
			t.Errorf("the page holds %q", not)
		}
	}
	if strings.Contains(page, "project <code") {
		t.Error("a global fix's page names a project")
	}
	// The four checks with a count, and none for the check that judged no
	// window.
	want := []string{"2099-01-18: 3", "2099-01-25: 4", "2099-02-01: 3", "2099-03-01: 0"}
	if got := pagePoints(page); !reflect.DeepEqual(got, want) {
		t.Errorf("points: %q", got)
	}
	if n := strings.Count(page, `stroke-dasharray="2 3"`); n != 4 {
		t.Errorf("%d dashed lines for two applies, a rewording and a revert", n)
	}
	if lstree(t, home) != before {
		t.Error("coach history <id> --html changed the home")
	}
}

// TestStoryChartFollowsEvents: one slot per event in the order BuildStory
// returns them, a proposed week before the apply that came from a later week
// included; a point at each check with a count; a mark at each apply,
// rewording and revert and nowhere else.
func TestStoryChartFollowsEvents(t *testing.T) {
	home := storyFixture(t)
	s := storyOf(t, home, "", storyFix)
	p := storyChart(s)
	if len(p.Slots) != len(s.Events) || len(p.Points) != len(s.Events) {
		t.Fatalf("%d slots and %d points for %d events", len(p.Slots), len(p.Points), len(s.Events))
	}
	slots := []string{"2099-01-04", "2099-01-12", "2099-01-18", "2099-01-25", "2099-02-01", "2099-02-03", "2099-02-09",
		"2099-02-10", "2099-02-15", "2099-02-23", "2099-03-01"}
	if !reflect.DeepEqual(p.Slots, slots) {
		t.Errorf("slots: %q", p.Slots)
	}
	if s.Events[8].Kind != coach.EventProposed || s.Events[9].Kind != coach.EventApplied || s.Events[9].Label != "2099-02-22" {
		t.Fatalf("the fixture no longer has a proposed week before the second apply: %+v", s.Events[8:10])
	}
	marks := []report.StoryMark{{Slot: 1, Label: "applied, from 2099-01-11"}, {Slot: 5, Label: "reworded"},
		{Slot: 7, Label: "reverted"}, {Slot: 9, Label: "applied, from 2099-02-22"}}
	if !reflect.DeepEqual(p.Marks, marks) {
		t.Errorf("marks: %+v", p.Marks)
	}
	points := map[int]float64{2: 3, 3: 4, 4: 3, 10: 0}
	for i, pt := range p.Points {
		v, ok := points[i]
		if pt.OK != ok || pt.Value != v {
			t.Errorf("slot %d (%s): %+v", i, s.Events[i].Kind, pt)
		}
	}
	// A story with its events in another order charts in that order.
	s.Events[0], s.Events[1] = s.Events[1], s.Events[0]
	if q := storyChart(s); q.Slots[0] != "2099-01-12" || q.Marks[0].Slot != 0 {
		t.Errorf("the chart does not follow the events: %q, %+v", q.Slots, q.Marks)
	}
}

// TestCoachHistoryHTMLProject: a project fix's page names the project, a
// window with a word in place of its count is a gap and never a 0, and a
// count read from a saved week is a point.
func TestCoachHistoryHTMLProject(t *testing.T) {
	home := storyFixture(t)
	checks := filepath.Join(home, "claude-weekly-insights", "coach", "projects", coach.ProjectKey(storyProject), "checks.jsonl")
	saved := `{"checked_at":"2099-02-02T09:00:00Z","id":"` + storyOwn + `","rule":"R3","project":"` + storyProject +
		`","applied_at":"2099-01-12T09:00:00Z","weeks_observed":3,"present":true,"before":{"window":"2099-01-11","count":5},` +
		`"after":[{"window":"2099-01-18","count":4},{"window":"2099-01-25","count":0},{"window":"2099-02-01","count":2}],` +
		`"saved":["2099-02-01"],"outcome":"holding","reason":"5 to 2, within the noise floor"}` + "\n"
	writeFile(t, checks, readFile(t, checks)+saved)
	args := []string{storyOwn, "--project", storyProject}
	text, err := storyRun(args...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "5 to not saved") || !strings.Contains(text, "5 to 2 "+coach.SavedWeekNote) {
		t.Fatalf("the fixture has no gap or no saved week:\n%s", text)
	}
	page, err := storyRun(append(args, "--html")...)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "history-id-project.html", page)
	if got := pageText(t, page); got != text || !strings.HasPrefix(got, "project "+storyProject+"\n") {
		t.Errorf("the page's text is not what coach history <id> --project prints:\n%s", got)
	}
	if !strings.Contains(page, `project <code class="project-path">`+storyProject+`</code>`) {
		t.Errorf("the page does not name the project:\n%s", page)
	}
	want := []string{"2099-01-18: 4", "2099-02-01: 2"}
	if got := pagePoints(page); !reflect.DeepEqual(got, want) {
		t.Errorf("points, with 2099-01-25 a gap: %q", got)
	}
	// Nothing joins the two counts across the gap.
	if strings.Contains(page, "<polyline") {
		t.Errorf("a line runs across the window that was not counted:\n%s", page)
	}
	p := storyChart(storyOf(t, home, storyProject, storyOwn))
	if p.Slots[3] != "2099-01-25" || p.Points[3].OK {
		t.Errorf("the window that was not saved has a point: %q %+v", p.Slots, p.Points)
	}
}

// TestCoachHistoryHTMLRefused: --html without an ID, with --projects and with
// --json is an error with nothing printed and nothing written.
func TestCoachHistoryHTMLRefused(t *testing.T) {
	home := storyFixture(t)
	before := lstree(t, home)
	const both = "--html prints a page and --json prints data: use one of them"
	for _, c := range []struct {
		want string
		args []string
	}{
		{htmlNeedsID, []string{"--html"}},
		{htmlNeedsID, []string{"--html", "--json"}},
		{htmlNeedsID, []string{"--html", "--project", storyProject}},
		{htmlNeedsID, []string{"--projects", "--html"}},
		{htmlNeedsID, []string{"--html", "--projects", "--json"}},
		{both, []string{storyFix, "--html", "--json"}},
		{both, []string{"--json", storyFix, "--html"}},
		{both, []string{"--html", "--json", storyOwn, "--project", storyProject}},
		{"--projects shows every project and takes no ID: use coach history <id> --project DIR for one project's fix",
			[]string{storyFix, "--html", "--projects"}},
		{"no applied fix has the ID ffffffffffff", []string{"ffffffffffff", "--html"}},
	} {
		if out, err := storyRun(c.args...); err == nil || err.Error() != c.want || out != "" {
			t.Errorf("%q: %v\n%s", c.args, err, out)
		}
	}
	if lstree(t, home) != before {
		t.Error("a refused coach history --html wrote")
	}
}

// TestCoachHistoryHTMLReadsOnlyReports: with a CLAUDE.md, a transcript, a
// saved week and the project directory in place, and with all of them gone,
// the pages are the same bytes, and the reports directory is as it was.
func TestCoachHistoryHTMLReadsOnlyReports(t *testing.T) {
	home := storyFixture(t)
	project := filepath.Join(home, "work", "demo-app")
	reports := filepath.Join(home, "claude-weekly-insights")
	from := filepath.Join(reports, "coach", "projects", coach.ProjectKey(storyProject))
	to := filepath.Join(reports, "coach", "projects", coach.ProjectKey(project))
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	applied := filepath.Join(reports, "coach", "applied.jsonl")
	writeFile(t, applied, strings.ReplaceAll(readFile(t, applied), storyProject, project))
	claude := filepath.Join(home, ".claude")
	for path, text := range map[string]string{
		filepath.Join(claude, "CLAUDE.md"):                               "# Mine\n",
		filepath.Join(claude, "projects", "-work", "a.jsonl"):            "{}\n",
		filepath.Join(claude, "usage-data", "session-meta", "a.json"):    "{}\n",
		filepath.Join(claude, "usage-data", "weekly", "2099-01-18.json"): "{}\n",
		filepath.Join(project, "CLAUDE.md"):                              "# Project\n",
		filepath.Join(home, ".config", "weekly-insights", "config.json"): "{}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, text)
	}
	run := func() string {
		var all strings.Builder
		for _, args := range [][]string{{storyFix, "--html"}, {storyOwn, "--project", project, "--html"}} {
			out, err := storyRun(args...)
			if err != nil {
				t.Fatalf("%q: %v", args, err)
			}
			all.WriteString(out)
		}
		return all.String()
	}
	kept := lstree(t, reports)
	with := run()
	for _, dir := range []string{claude, filepath.Join(home, "work"), filepath.Join(home, ".config")} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	if without := run(); without != with {
		t.Errorf("the pages changed when everything outside the reports directory was gone:\n%s", without)
	}
	if lstree(t, reports) != kept {
		t.Error("coach history <id> --html changed the reports directory")
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 {
		t.Errorf("the home holds more than the reports directory: %v, %v", entries, err)
	}
}
