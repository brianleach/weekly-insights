package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
)

// threeWindows heads the table of a project's last windows, which the page
// shows only where it has no history of saved weeks.
const threeWindows = "<th>Window</th>"

// newHistoryHome is a home for week runs whose only saved weeks are the ones
// the test saves.
func newHistoryHome(t *testing.T) *weekProjects {
	t.Helper()
	w := newWeekProjects(t)
	if err := os.Remove(filepath.Join(w.root, "weekly", "2026-01-10.json")); err != nil {
		t.Fatal(err)
	}
	return w
}

// label is the end of the week k weeks from the first; the week run ends on
// label(2).
func (w *weekProjects) label(k int) string { return w.base.AddDate(0, 0, 7*k).Format("2006-01-02") }

// page is projects.html of a week run.
func (w *weekProjects) page(extra ...string) string {
	w.t.Helper()
	_, dir, err := w.run(extra...)
	if err != nil {
		w.t.Fatal(err)
	}
	return readFile(w.t, filepath.Join(dir, "projects.html"))
}

// sectionRows are the rows of the history in dir's section of the page, written
// as the text of report --project has them.
func (w *weekProjects) sectionRows(page, dir string) []string {
	w.t.Helper()
	return pageRows(w.t, beforeKinds(w.t, pageSection(w.t, page, dir)))
}

// beforeKinds is a section up to what goes wrong in the project by kind: the line
// with its numbers, the word and the history.
func beforeKinds(t *testing.T, section string) string {
	t.Helper()
	before, _, ok := strings.Cut(section, callsHead)
	if !ok {
		t.Fatalf("no kinds in the section:\n%s", section)
	}
	return before
}

// fiveWeeks has demo-app in five weeks, a subdirectory of it in one, notes in
// two and a sibling whose name starts the same in the last. Every week but the
// last is saved; the week run saves that one.
func fiveWeeks(t *testing.T) *weekProjects {
	t.Helper()
	w := newHistoryHome(t)
	app, notes := w.work("demo-app"), w.work("notes")
	for _, d := range []string{app, notes, w.work("demo-app-old")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.week(app, in(t, w.label(-2)), 4, 2)
	w.week(app, in(t, w.label(-1)), 3, 0)
	w.week(w.work("demo-app/api"), in(t, w.label(-1)), 2, 2)
	w.week(notes, in(t, w.label(-1)), 3, 1)
	w.week(app, in(t, w.label(0)), 5, 5)
	w.week(app, in(t, w.label(1)), 4, 1)
	w.week(app, in(t, w.label(2)), 6, 3)
	w.week(notes, in(t, w.label(2)), 3, 3)
	w.week(w.work("demo-app-old"), in(t, w.label(2)), 5, 5)
	for k := -2; k <= 1; k++ {
		w.save(w.label(k))
	}
	return w
}

// TestWeekProjectsPageHasEverySavedWeek: a project's section has two charts and
// the rows report --project prints for that directory, the newest the week just
// saved, and not the table of three windows.
func TestWeekProjectsPageHasEverySavedWeek(t *testing.T) {
	w := fiveWeeks(t)
	page := w.page()
	if strings.Contains(page, "<script") || strings.Contains(page, threeWindows) {
		t.Errorf("a script or a table of windows on\n%s", page)
	}
	if n := strings.Count(page, "One point per saved week"); n != 1 {
		t.Errorf("the charts are explained %d times, want once", n)
	}
	for _, name := range []string{"demo-app", "notes", "demo-app-old"} {
		dir := w.work(name)
		s := pageSection(t, page, dir)
		want := weekRows(t, w.report("--project", dir))
		wantRows(t, name, w.sectionRows(page, dir), want...)
		if len(want) != 5 || !strings.HasPrefix(want[4], "| "+w.label(2)+" | ") {
			t.Errorf("%s: rows %q", name, want)
		}
		if n := strings.Count(beforeKinds(t, s), "<svg "); n != 2 {
			t.Errorf("%s: %d charts, want 2", name, n)
		}
		if !strings.Contains(s, "</p>\n<div class=\"charts-row\">") {
			t.Errorf("%s: the charts do not follow the word:\n%s", name, s)
		}
	}
	wantRows(t, "demo-app", w.sectionRows(page, w.work("demo-app")),
		"| "+w.label(-2)+" | 4 | 4 of 4 | 6 | 6 | 1.50 |",
		"| "+w.label(-1)+" | 5 | 5 of 5 | 6 | 6 | 1.20 |",
		"| "+w.label(0)+" | 5 | 5 of 5 | 15 | 15 | 3.00 |",
		"| "+w.label(1)+" | 4 | 4 of 4 | 3 | 3 | 0.75 |",
		"| "+w.label(2)+" | 6 | 6 of 6 | 9 | 9 | 1.50 |")
	// The sibling is not under demo-app, and demo-app is not under it.
	wantRows(t, "demo-app-old", w.sectionRows(page, w.work("demo-app-old"))[3:],
		"| "+w.label(1)+" | 0 | no sessions | no sessions | no sessions | no sessions |",
		"| "+w.label(2)+" | 5 | 5 of 5 | 15 | 15 | 3.00 |")
}

// TestWeekProjectsPageStaysWhenTranscriptsAreGone: with every transcript and
// all metadata from before the window deleted, the weeks before read as they
// did.
func TestWeekProjectsPageStaysWhenTranscriptsAreGone(t *testing.T) {
	w := fiveWeeks(t)
	app := w.work("demo-app")
	before := w.sectionRows(w.page(), app)
	// The sessions of the weeks before the window are the first 21 made.
	w.lose(1, 21, true)
	after := w.sectionRows(w.page("--replace"), app)
	wantRows(t, "after the delete", after, before...)
	if len(after) != 5 {
		t.Errorf("rows %q", after)
	}
}

// TestWeekProjectsPageGapWords: a week nobody saved and a week of a version
// that did not save the numbers say so in the section, and break the chart.
func TestWeekProjectsPageGapWords(t *testing.T) {
	w := fiveWeeks(t)
	if err := os.Remove(filepath.Join(w.root, "weekly", snapshot.FileName(w.label(0), 7))); err != nil {
		t.Fatal(err)
	}
	w.without(w.label(-2), "by_project", "sources")
	app := w.work("demo-app")
	page := w.page()
	rows := w.sectionRows(page, app)
	gap := w.base.AddDate(0, 0, -6).Format("2006-01-02") + " to " + w.label(0)
	wantRows(t, "gaps", rows[:3],
		"| "+w.label(-2)+" | 4 | not saved | not saved | not saved | not saved |",
		"| "+w.label(-1)+" | 5 | 5 of 5 | 6 | 6 | 1.20 |",
		"| "+gap+" | no week saved | no week saved | no week saved | no week saved | no week saved |")
	s := beforeKinds(t, pageSection(t, page, app))
	charts := strings.Split(s, "<svg ")[1:]
	// Sessions: two weeks, a gap, two weeks. The rate: one week alone, a gap,
	// two weeks.
	if len(charts) != 2 || strings.Count(charts[0], "<polyline") != 2 || strings.Count(charts[0], "<circle") != 4 ||
		strings.Count(charts[1], "<polyline") != 1 || strings.Count(charts[1], "<circle") != 3 {
		t.Errorf("charts:\n%s", s)
	}
}

// withoutHistory is the page the same projects give with no saved week to
// show: the page as it was before there was a history.
func (w *weekProjects) withoutHistory(days string) string {
	w.t.Helper()
	list := listSaved
	defer func() { listSaved = list }()
	// What a failed listing returns beside its error is not shown either.
	listSaved = func(p store.Paths) ([]snapshot.Snapshot, error) {
		snaps, _ := list(p)
		return snaps, errors.New("not listed")
	}
	return w.page("--days", days, "--replace")
}

// TestWeekProjectsPageKeepsThreeWindows: a window of another length, saved weeks
// that cannot be listed, and a project no saved week holds each keep the table
// of the last windows, and nothing of the history is on such a page.
func TestWeekProjectsPageKeepsThreeWindows(t *testing.T) {
	w := fiveWeeks(t)
	app := w.work("demo-app")
	plain := func(what, page string, tables int) {
		t.Helper()
		if strings.Count(page, threeWindows) != tables || strings.Contains(page, "charts-row") ||
			strings.Contains(page, "<svg") || strings.Contains(page, "saved week") {
			t.Errorf("%s: want %d tables of windows and no history:\n%s", what, tables, page)
		}
	}

	unlisted := w.withoutHistory("7")
	plain("saved weeks not listed", unlisted, 3)
	if !strings.Contains(pageSection(t, unlisted, app), "<tr><td>"+w.label(1)+" .. "+w.label(2)+"</td><td>6</td><td>6</td><td>9</td><td>1.50</td></tr>") {
		t.Errorf("no row of this week:\n%s", unlisted)
	}

	// A bundle of 14 days is the page it would be with no saved week at all.
	long := w.page("--days", "14")
	plain("14 days", long, 3)
	if want := w.withoutHistory("14"); long != want {
		t.Errorf("14 days:\n%s\nwant\n%s", long, want)
	}

	// A project the page has and no saved week does: its own section keeps the
	// windows, the others have their history.
	if err := os.Remove(filepath.Join(w.root, "weekly", snapshot.FileName(w.label(-1), 7))); err != nil {
		t.Fatal(err)
	}
	rows := []coach.ProjectRow{{Project: app}, {Project: w.work("nothing")}}
	got := projectHistories(rows, 7, savedOnce(w.paths()))
	if len(got) != 1 || !strings.Contains(got[app], "<table class=\"projects\">") {
		t.Errorf("histories %v", got)
	}
	page := coach.ProjectsHTML(coach.ProjectsPage{Title: "t", Projects: []coach.ProjectRow{
		{Project: app, Trend: coach.NewTrend(make([]coach.TrendWindow, 3), 3, 7)},
		{Project: w.work("nothing"), Trend: coach.NewTrend(windowsOf(w), 3, 7)}}, History: got, HistoryHead: "<style>.x{}</style>", HistoryNote: "note"})
	if strings.Contains(pageSection(t, page, app), threeWindows) || !strings.Contains(pageSection(t, page, w.work("nothing")), threeWindows) ||
		!strings.Contains(page, "<style>.x{}</style>") {
		t.Errorf("page:\n%s", page)
	}
}

// windowsOf are three windows with dates, as a trend has them.
func windowsOf(w *weekProjects) []coach.TrendWindow {
	var out []coach.TrendWindow
	for k := 0; k < 3; k++ {
		out = append(out, coach.TrendWindow{Start: w.label(k-1) + "T00:00:00Z", End: w.label(k) + "T00:00:00Z"})
	}
	return out
}

// TestWeekProjectsListsSavedWeeksOnce: the project check and every section of
// the page share one listing of the saved weeks.
func TestWeekProjectsListsSavedWeeksOnce(t *testing.T) {
	w := newHistoryHome(t)
	w.fix("alpha", 5)
	w.fix("beta", 0)
	lists := 0
	list := listSaved
	t.Cleanup(func() { listSaved = list })
	listSaved = func(p store.Paths) ([]snapshot.Snapshot, error) {
		lists++
		return list(p)
	}
	got := w.steps(loadedOnce(w.paths()))
	if got.checkErr != nil || got.rankErr != nil || len(got.checked) != 2 || lists != 1 {
		t.Errorf("saved weeks listed %d times, want once: %+v", lists, got)
	}
}

// TestWeekProjectsHistoryOddPath: a path with markup in it has one section with
// its history, and nothing of the path reaches the page raw.
func TestWeekProjectsHistoryOddPath(t *testing.T) {
	w := newHistoryHome(t)
	dir := w.work("<b>it's\n\"odd\"")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	w.week(dir, in(t, w.label(2)), 4, 2)
	page := w.page()
	if strings.Contains(page, "<b>it") || strings.Contains(page, "\n\"odd\"") {
		t.Errorf("the path is raw on\n%s", page)
	}
	head := "<h2>" + strings.ReplaceAll(strings.NewReplacer("<", "&lt;", ">", "&gt;", "'", "&#39;", `"`, "&#34;").Replace(dir), "\n", `\012`) + "</h2>"
	_, s, ok := strings.Cut(page, head)
	if !ok || strings.Count(page, head) != 1 {
		t.Fatalf("no one section %q on\n%s", head, page)
	}
	s, _, _ = strings.Cut(s, "<h2")
	wantRows(t, "odd path", pageRows(t, beforeKinds(t, s)), "| "+w.label(2)+" | 4 | 4 of 4 | 6 | 6 | 1.50 |")
}

// TestCoachProjectsHasNoHistory: coach --projects prints its three windows and
// nothing of the history, as text and as JSON, with saved weeks and without.
func TestCoachProjectsHasNoHistory(t *testing.T) {
	w := fiveWeeks(t)
	run := func(extra ...string) string {
		t.Helper()
		out, err := captureStdout(t, func() error { return cmdCoach(append(w.weekArgs(), append([]string{"--projects"}, extra...)...)) })
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	w.page()
	text, js := run(), run("--json")
	if err := os.RemoveAll(filepath.Join(w.root, "weekly")); err != nil {
		t.Fatal(err)
	}
	if got := run(); got != text {
		t.Errorf("text changed:\n%s\nwas\n%s", got, text)
	}
	if got := run("--json"); got != js {
		t.Errorf("JSON changed:\n%s\nwas\n%s", got, js)
	}
	for _, word := range []string{"saved week", "no week saved", "charts-row"} {
		if strings.Contains(text+js, word) {
			t.Errorf("%q in the output of coach --projects", word)
		}
	}
	if !strings.Contains(text, "the weeks before)") || strings.Count(js, `"windows"`) != 3 {
		t.Errorf("the three windows are gone:\n%s\n%s", text, js)
	}
}
