package main

import (
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
)

// failedRun is a command that failed for its own reasons, with a word that is
// the user's.
var failedRun = failure{"Bash", `{"command":"markedword --check"}`, "exit status 1: markedtext"}

// saved is the week that ended on label, as it is on disk.
func (h *projectHome) saved(label string) snapshot.Snapshot {
	h.t.Helper()
	s, err := snapshot.LoadWindow(h.paths(), label, 7)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// save runs aggregate for the week that ends on label.
func (h *projectHome) save(label string, extra ...string) {
	h.t.Helper()
	if stderr, err := h.saveCmd("aggregate", label, append(extra, "--replace")...); err != nil {
		h.t.Fatalf("%v\n%s", err, stderr)
	}
}

func (h *projectHome) report(args ...string) string {
	h.t.Helper()
	out, err := captureStdout(h.t, func() error { return cmdReport(append([]string{"--root", h.root}, args...)) })
	if err != nil {
		h.t.Fatalf("report %v: %v", args, err)
	}
	return out
}

// projectLines are the rows of the projects table, without its head.
func projectLines(t *testing.T, out string) []string {
	t.Helper()
	const head = "## Projects\n\n| Project | Sessions | Transcripts read | Failed calls | Avoidable | Avoidable per session | Last week |\n|---|---:|---:|---:|---:|---:|---:|\n"
	_, table, ok := strings.Cut(out, head)
	if !ok {
		t.Fatalf("no table of projects:\n%s", out)
	}
	table, _, _ = strings.Cut(table, "\n\n")
	return strings.Split(table, "\n")
}

// tableOf is the same table as rows of text cells.
func (h *projectHome) tableOf(args ...string) []string {
	h.t.Helper()
	var out []string
	for _, l := range projectLines(h.t, h.report(args...)) {
		out = append(out, strings.ReplaceAll(l, filepath.Join(h.home, "work")+"/", ""))
	}
	return out
}

func wantRows(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n%s\nwant:\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestWeekSavesEachProject: aggregate and week save the same counts for each
// recorded path. They add up to those of the week, and what the config leaves
// out and what the user typed is not among them.
func TestWeekSavesEachProject(t *testing.T) {
	for _, cmd := range []string{"aggregate", "week"} {
		h := newProjectHome(t)
		app, web, notes := h.repo("demo-app"), h.work("demo-app/web"), h.work("notes")
		h.add(app, baseWeek, map[string]int{"wrong_approach": 2, "made up label": 1, "slow_or_verbose": 0, "user_unclear": -2}, editBeforeRead, deniedStatus)
		h.add(app, baseWeek, map[string]int{"wrong_approach": 1}, missingPath, failedRun)
		h.add(app, baseWeek, nil)
		h.add(web, baseWeek, nil, missingPath)
		h.add(notes, baseWeek, map[string]int{})
		h.add(notes, baseWeek, nil, editBeforeRead)
		h.lose(6, 6, false)
		h.add("", baseWeek, nil, failedRun)
		h.add(h.work("secret-app"), baseWeek, map[string]int{"wrong_approach": 5}, missingPath)
		h.add(app, baseWeek, nil, missingPath) // too short to count
		h.messages(9, 1)
		cfg := filepath.Join(h.home, "config.json")
		writeFile(t, cfg, `{"exclude_project_globs":["*/secret-app"]}`)
		week := filepath.Join(h.root, "weekly", "2026-01-10.json")
		if err := os.Remove(week); err != nil {
			t.Fatal(err)
		}
		// --include-scratch, which saveCmd gives, would count them all.
		// These facets are too short for the validate step of week.
		if stderr, err := h.saveCmd(cmd, "2026-01-10", "--include-scratch=false", "--config", cfg); err != nil && err.Error() != "1 step(s) failed: validate" {
			t.Fatalf("%v\n%s", err, stderr)
		}

		s, none := h.saved("2026-01-10"), map[string]int{}
		want := map[string]snapshot.ProjectCounts{
			app: {Sessions: 3, TranscriptsRead: 3, Failed: 12, Avoidable: 6,
				Known:       map[string]int{"harness_rule/edit_before_read": 3, "shell_error/no_such_file": 3},
				FacetSource: map[string]int{"canonical": 2}, Friction: map[string]int{"wrong_approach": 3, "other": 1}},
			web: {Sessions: 1, TranscriptsRead: 1, Failed: 3, Avoidable: 3,
				Known: map[string]int{"shell_error/no_such_file": 3}, FacetSource: none, Friction: none},
			notes: {Sessions: 2, TranscriptsRead: 1, Known: none, FacetSource: map[string]int{"canonical": 1}, Friction: none},
			"?":   {Sessions: 1, TranscriptsRead: 1, Failed: 3, Known: none, FacetSource: none, Friction: none},
		}
		if !reflect.DeepEqual(s.ByProject, want) {
			t.Errorf("%s saved %+v\nwant %+v", cmd, s.ByProject, want)
		}
		sum, friction := addUp(s.ByProject, func(string) bool { return true }), map[string]int{}
		for path, c := range s.ByProject {
			if c.Sessions != s.Projects[path] {
				t.Errorf("%s: %d sessions, projects has %d", path, c.Sessions, s.Projects[path])
			}
			for label, n := range c.Friction {
				friction[label] += n
			}
		}
		if sum.Sessions != s.Sessions.Substantive || sum.Failed != s.Failures.Total || sum.Avoidable != s.Failures.SelfInflicted ||
			len(s.Projects) != len(s.ByProject) || !reflect.DeepEqual(friction, s.Friction) {
			t.Errorf("%s: they add up to %+v and %v, the week has %+v, %+v and %v", cmd, sum, friction, s.Sessions, s.Failures, s.Friction)
		}
		file := readFile(t, week)
		for _, word := range []string{"secret-app", "markedword", "markedtext", "missing", "Edit"} {
			if strings.Contains(file, word) {
				t.Errorf("%s: %q is in the saved week", cmd, word)
			}
		}
	}
}

// threeProjectWeeks has demo-app, with a subdirectory, notes and old-tool in two
// weeks. The transcripts of old-tool are gone before anything is saved.
func threeProjectWeeks(t *testing.T) *projectHome {
	t.Helper()
	h := newProjectHome(t)
	h.repo("demo-app")
	h.week(h.work("demo-app"), baseWeek, 4, 4)
	h.week(h.work("notes"), baseWeek, 4, 1)
	h.week(h.work("demo-app"), openWeek, 3, 1)
	h.week(h.work("demo-app/web"), openWeek, 2, 1)
	h.week(h.work("notes"), openWeek, 5, 4)
	from := h.sessions
	h.week(h.work("old-tool"), openWeek, 7, 7)
	h.loseTranscripts(from, h.sessions)
	h.save("2026-01-10")
	h.save("2026-01-17")
	return h
}

// TestReportStaysWhenTranscriptsAreGone: the numbers of each project are read
// from the saved week, and print the same without the files they came from.
func TestReportStaysWhenTranscriptsAreGone(t *testing.T) {
	h := threeProjectWeeks(t)
	pages := func() string {
		dir := t.TempDir()
		h.report("--html", "--out", dir)
		return readFile(t, filepath.Join(dir, "week-2026-01-10.html")) + readFile(t, filepath.Join(dir, "week-2026-01-17.html"))
	}
	text, page, all := h.report(), h.report("--html"), pages()
	wantRows(t, "report", h.tableOf(),
		"| notes | 5 | 5 of 5 | 12 | 12 | 2.40 | 0.75 |",
		"| demo-app | 5 | 5 of 5 | 6 | 6 | 1.20 | 3.00 |",
		"| old-tool | 7 | none of 7 | not known | not known | not known | no sessions |")
	wantRows(t, "report --current", h.tableOf("--current", "2026-01-10"),
		"| demo-app | 4 | 4 of 4 | 12 | 12 | 3.00 | not compared |",
		"| notes | 4 | 4 of 4 | 3 | 3 | 0.75 | not compared |")
	h.lose(1, 18, true)
	h.loseMetadata(19, 25)
	if h.report() != text || h.report("--html") != page || pages() != all {
		t.Error("the report changed")
	}
	if !strings.HasSuffix(all, page) {
		t.Error("report --html and --out print different pages")
	}
}

// TestMissingTranscriptsAreNotKnown: no count stands where nothing was read, and
// no rate where fewer than three sessions were, this week or the one before.
func TestMissingTranscriptsAreNotKnown(t *testing.T) {
	h := newProjectHome(t)
	for _, lost := range []int{7, 5, 4, 2} {
		name := h.work(fmt.Sprintf("lost-%d", lost))
		h.week(name, baseWeek, 7, 7)
		h.week(name, openWeek, 7, 7)
		h.loseTranscripts(h.sessions-7, h.sessions-7+lost)
		h.loseTranscripts(h.sessions-14, h.sessions-14+lost)
	}
	h.save("2026-01-10")
	h.save("2026-01-17")
	wantRows(t, "report", h.tableOf(),
		"| lost-2 | 7 | 5 of 7 | 15 | 15 | 3.00 | 3.00 |",
		"| lost-4 | 7 | 3 of 7 | 9 | 9 | 3.00 | 3.00 |",
		"| lost-5 | 7 | 2 of 7 | 6 | 6 | - | - |",
		"| lost-7 | 7 | none of 7 | not known | not known | not known | not known |")
}

// TestCleanWeekKeepsItsTranscripts: without failed calls a week still holds that
// its transcripts were read, so it is not saved over when one is gone.
func TestCleanWeekKeepsItsTranscripts(t *testing.T) {
	for _, cmd := range []string{"aggregate", "week"} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 4, 0)
		h.save("2026-01-10")
		week := filepath.Join(h.root, "weekly", "2026-01-10.json")
		if err := os.Remove(week + ".before-replace"); err != nil { // of the one every projectHome has
			t.Fatal(err)
		}
		before := readFile(t, week)
		h.lose(1, 1, false)

		_, err := h.saveCmd(cmd, "2026-01-10")
		if err == nil || !strings.Contains(err.Error(), "the saved week 2026-01-10 was kept and nothing was written: 1 of its transcripts are gone, and what is saved from them for its projects would be lost; to save it anyway") ||
			strings.Contains(err.Error(), "failed calls") || readFile(t, week) != before {
			t.Fatalf("%s: %v", cmd, err)
		}
		if _, err := h.saveCmd(cmd, "2026-01-10", "--replace"); err != nil || readFile(t, week+".before-replace") != before {
			t.Fatalf("%s --replace: %v", cmd, err)
		}
		if c := h.saved("2026-01-10").ByProject[h.project]; c.TranscriptsRead != 3 {
			t.Errorf("%s --replace saved %+v", cmd, c)
		}
		for _, name := range []string{week, week + ".before-replace"} {
			if fi, err := os.Stat(name); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: %v, %v", name, fi.Mode(), err)
			}
		}
		h.week(h.project, openWeek, 3, 0)
		if _, err := h.saveCmd(cmd, "2026-01-17"); err != nil {
			t.Errorf("%s, the next week: %v", cmd, err)
		}
	}
}

// without takes fields out of the file of a saved week, as an older version
// would have written it.
func (h *projectHome) without(label string, fields ...string) {
	h.t.Helper()
	path := filepath.Join(h.root, "weekly", label+".json")
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(h.t, path)), &m); err != nil {
		h.t.Fatal(err)
	}
	for _, f := range fields {
		if _, ok := m[f]; !ok {
			h.t.Fatalf("no %s in %s", f, path)
		}
		delete(m, f)
	}
	b, _ := json.Marshal(m)
	writeFile(h.t, path, string(b))
}

// TestWeekFromBeforeProjects: the report of such a week prints the list it always
// did and one line more, and the week after it says that there is nothing to
// compare with. A clean one is saved again as before.
func TestWeekFromBeforeProjects(t *testing.T) {
	for _, fields := range [][]string{{"by_project"}, {"by_project", "sources"}} {
		h := newProjectHome(t)
		list := ""
		for i := range 9 { // the list has the first 8
			dir := fmt.Sprintf("/work/p%d", i)
			h.week(dir, baseWeek, 3, 0)
			if i < 8 {
				list += "- " + dir + ": 3\n"
			}
		}
		h.week("/work/p0", openWeek, 3, 1)
		h.save("2026-01-10")
		h.save("2026-01-17")
		h.without("2026-01-10", fields...)
		week := filepath.Join(h.root, "weekly", "2026-01-10.json")
		before := readFile(t, week)

		const line = "The failed calls of each project were not saved for this week."
		if out := h.report("--current", "2026-01-10"); !strings.HasSuffix(out, "\n## Projects\n\n"+list+"\n_"+line+"_\n") {
			t.Errorf("%v: %s", fields, out)
		}
		page := h.report("--html", "--current", "2026-01-10")
		if strings.Count(page, line) != 1 || strings.Contains(page, "<table") || strings.Contains(page, notKnown) {
			t.Errorf("%v: %s", fields, page)
		}
		wantRows(t, "the week after", h.tableOf(), "| /work/p0 | 3 | 3 of 3 | 3 | 3 | 1.00 | not saved |")
		if readFile(t, week) != before {
			t.Error("the old week changed")
		}
		h.lose(1, 1, false)
		if _, err := h.saveCmd("aggregate", "2026-01-10"); err != nil || h.saved("2026-01-10").ByProject["/work/p0"].TranscriptsRead != 2 {
			t.Errorf("%v: a clean week of an older version: %v", fields, err)
		}
	}
}

// TestWeekWithoutSessions is not one of an older version.
func TestWeekWithoutSessions(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, openWeek, 3, 0)
	h.save("2026-01-10")
	h.save("2026-01-17")
	if out := h.report("--current", "2026-01-10"); !strings.HasSuffix(out, "\n## Projects\n\n_None recorded._\n\n") {
		t.Error(out)
	}
	if page := h.report("--html", "--current", "2026-01-10"); !strings.Contains(page, "<h2 id=\"projects\">Projects</h2>\n<p class=\"empty\">None recorded.</p>\n") {
		t.Error(page)
	}
	wantRows(t, "the week after", h.tableOf(), "| demo-app | 3 | 3 of 3 | 0 | 0 | 0.00 | no sessions |")
}

// TestOtherLengthIsNotCompared: report takes the saved week before, whatever its
// length, and a rate over 30 days is not last week's.
func TestOtherLengthIsNotCompared(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 3, 3)
	h.week(h.project, openWeek, 3, 1)
	h.save("2026-01-10", "--days", "30")
	h.save("2026-01-17")
	if err := os.Remove(filepath.Join(h.root, "weekly", "2026-01-10.json")); err != nil {
		t.Fatal(err)
	}
	if out := h.report(); !strings.Contains(out, "Comparing against **2026-01-10** (3 sessions).") {
		t.Fatal(out)
	}
	want := "| demo-app | 3 | 3 of 3 | 3 | 3 | 1.00 | not compared |"
	wantRows(t, "after 30 days", h.tableOf(), want)
	h.save("2026-01-10")
	wantRows(t, "after 7 days", h.tableOf("--previous", "2026-01-10"), strings.Replace(want, "not compared", "3.00", 1))
}

// TestReportRanksAsCoachProjects is the deciding test for the names, the order
// and the numbers: those of coach --projects for the same window.
func TestReportRanksAsCoachProjects(t *testing.T) {
	h := newProjectHome(t)
	h.repo("demo-app")
	h.week(h.work("demo-app"), baseWeek, 3, 2)
	h.week(h.work("demo-app/web"), baseWeek, 2, 1)
	h.week(h.work("worse"), baseWeek, 5, 4)
	h.week(h.work("plain/deep"), baseWeek, 1, 1)
	h.week(h.work("plain"), baseWeek, 3, 0)
	h.week(h.work("tied-b"), baseWeek, 4, 1)
	h.week(h.work("tied-a"), baseWeek, 4, 1)
	h.week(h.work("few"), baseWeek, 2, 2)
	h.week(h.work("fewer"), baseWeek, 2, 0)
	h.week(h.home, baseWeek, 2, 1)
	h.week(h.claude, baseWeek, 1, 1)
	h.add("", baseWeek, nil, missingPath)
	h.save("2026-01-10")

	rep, err := h.projectsJSON()
	if err != nil || len(rep.Projects) != 7 {
		t.Fatalf("%+v, %v", rep.Projects, err)
	}
	var want []string
	for _, p := range rep.Projects {
		rate := "-"
		if p.Ranked {
			rate = fmt.Sprintf("%.2f", p.AvoidablePerSession)
		}
		want = append(want, fmt.Sprintf("| %s | %d | %d of %d | %d | %d | %s | not compared |", filepath.Base(p.Project), p.Sessions, p.Sessions, p.Sessions, p.Failures, p.Avoidable, rate))
	}
	outside := 0
	for _, o := range rep.Outside {
		outside += o.Sessions
	}
	want = append(want, fmt.Sprintf("| (no project) | %d | %d of %d | 9 | 9 | 2.25 | not compared |", outside, outside, outside))
	wantRows(t, "report", h.tableOf(), want...)

	// The page of week is made for the same rows.
	if stderr, err := h.saveCmd("week", "2026-01-10"); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	page := readFile(t, filepath.Join(h.reports(), "week-7d-2026-01-10", "weekly.html"))
	if page != h.report("--html") || strings.Count(page, "<tr><td") != len(want) {
		t.Error("weekly.html is not the page of report --html")
	}
}

// TestLastWeekIsOfTheSameProject: the week before is counted for the
// directories of this week, and a path is in no project in both or in neither.
func TestLastWeekIsOfTheSameProject(t *testing.T) {
	h := newProjectHome(t)
	repo, plain := h.repo("shelf/repo"), h.work("shelf")
	dotfiles := h.repo("dotfiles")
	n := func(avoidable int) snapshot.ProjectCounts {
		return snapshot.ProjectCounts{Sessions: 3, TranscriptsRead: 3, Failed: avoidable, Avoidable: avoidable}
	}
	type week = map[string]snapshot.ProjectCounts
	for name, c := range map[string]struct {
		now, before week
		claude      string
		want        []string // name, rate and last week
	}{
		"a subdirectory more":         {now: week{h.work("app/web"): n(3)}, before: week{h.work("app"): n(6), h.work("app/web"): n(9)}, want: []string{h.work("app/web") + " 1.00 3.00"}},
		"a directory more":            {now: week{h.work("app"): n(3)}, before: week{h.work("app/web"): n(9)}, want: []string{h.work("app") + " 1.00 3.00"}},
		"a name that starts alike":    {now: week{h.work("app"): n(3)}, before: week{h.work("app-two"): n(9)}, want: []string{h.work("app") + " 1.00 no sessions"}},
		"no project in both":          {now: week{"?": n(3)}, before: week{h.home: n(6)}, want: []string{"(no project) 1.00 2.00"}},
		"another project before":      {now: week{"?": n(3)}, before: week{h.work("app"): n(6)}, want: []string{"(no project) 1.00 no sessions"}},
		"in no project now":           {now: week{plain: n(3), repo: n(0)}, before: week{plain: n(6)}, want: []string{repo + " 0.00 no sessions", "(no project) 1.00 2.00"}},
		"in no project before":        {now: week{plain: n(3), "?": n(0)}, before: week{plain: n(6), repo: n(3)}, want: []string{plain + " 1.00 1.50", "(no project) 0.00 no sessions"}},
		"in a project only by before": {now: week{filepath.Join(dotfiles, "claude"): n(3)}, before: week{dotfiles: n(6)}, claude: filepath.Join(dotfiles, "claude"), want: []string{"(no project) 1.00 no sessions"}},
	} {
		w := snapshot.Window{Days: 7}
		claude := h.claude
		if c.claude != "" {
			claude = c.claude
		}
		var got []string
		for _, r := range projectRows(snapshot.Snapshot{Window: w, ByProject: c.now}, &snapshot.Snapshot{Window: w, ByProject: c.before}, h.home, claude) {
			got = append(got, r.Project+" "+r.Rate+" "+r.LastWeek)
		}
		wantRows(t, name, got, c.want...)
	}
}

// TestNoModelInputHasTheProjects: what progress and coach --draft send is the
// same with and without the counts by project.
func TestNoModelInputHasTheProjects(t *testing.T) {
	home, args, _, _ := draftFixture(t, draftReply)
	root := filepath.Join(home, ".claude", "usage-data")
	reports := filepath.Join(home, "claude-weekly-insights")
	if err := os.MkdirAll(reports, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"2026-01-03", "2026-01-10"} {
		writeFile(t, filepath.Join(reports, "insights-7d-"+label+".html"), "<html><body><h1>Claude Code Insights</h1><p>What you worked on</p></body></html>")
	}
	inputs := func() string {
		t.Helper()
		out, err := captureStdout(t, func() error {
			if err := cmdProgress([]string{"--root", root, "--dry-run"}); err != nil {
				return err
			}
			return cmdCoach(append(args, "--draft", "--dry-run"))
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	without := inputs()
	if !strings.Contains(without, "# Weekly trend") || !strings.Contains(without, "gap friction:wrong_approach") {
		t.Fatal(without)
	}
	const mark = "/work/projectmark"
	for _, label := range []string{"2026-01-03", "2026-01-10"} {
		path := filepath.Join(root, "weekly", label+".json")
		var s snapshot.Snapshot
		if err := json.Unmarshal([]byte(readFile(t, path)), &s); err != nil {
			t.Fatal(err)
		}
		s.ByProject = map[string]snapshot.ProjectCounts{mark: {Sessions: 12, TranscriptsRead: 12, Failed: 40, Avoidable: 30,
			Known: map[string]int{"harness_rule/edit_before_read": 30}, Friction: map[string]int{"wrong_approach": 4}}}
		b, _ := json.Marshal(s)
		writeFile(t, path, string(b))
	}
	if with := inputs(); with != without || strings.Contains(with, mark) {
		t.Errorf("the input changed:\n%s", with)
	}
}

// TestStrangePathsAreSpelledOut: no path breaks the table or the page.
func TestStrangePathsAreSpelledOut(t *testing.T) {
	h := newProjectHome(t)
	const path = "/work/a\nb|c<i>\"d\"\x1b[2J"
	quoted, _ := json.Marshal(path)
	h.week("PATH", baseWeek, 3, 0)
	for n := 1; n <= 3; n++ {
		meta := filepath.Join(h.root, "session-meta", sessionID(n)+".json")
		writeFile(t, meta, strings.Replace(readFile(t, meta), `"PATH"`, string(quoted), 1))
	}
	h.save("2026-01-10")
	const printed = `/work/a\012b|c<i>"d"\033[2J`
	wantRows(t, "report", h.tableOf(), "| "+strings.Replace(printed, "|", `\|`, 1)+" | 3 | 3 of 3 | 0 | 0 | 0.00 | not compared |")
	if page := h.report("--html"); !strings.Contains(page, ">"+html.EscapeString(printed)+"</td>") || strings.Contains(page, "<i>") {
		t.Error(page)
	}
}

// TestHundredProjectsStaySmall holds the size of a week with 100 paths that have
// every label there is.
func TestHundredProjectsStaySmall(t *testing.T) {
	full := snapshot.ProjectCounts{Sessions: 40, TranscriptsRead: 40, Failed: 400, Avoidable: 300,
		Known: map[string]int{}, FacetSource: map[string]int{"canonical": 20, "builtin": 20}, Friction: map[string]int{}}
	for _, l := range taxonomy.Frictions {
		full.Friction[l] = 100
	}
	// Every fixed name there is.
	for _, text := range []string{"sleep", "too complex to verify", "has not been read yet", "run_in_background"} {
		_, name := failures.Classify("Edit", "", "<tool_use_error>"+text)
		full.Known["harness_rule/"+name] = 100
	}
	for _, name := range []string{"zsh_word_splitting", "zsh_equals", "parse_error", "command_not_found", "no_such_file", "permission_denied"} {
		full.Known["shell_error/"+name] = 100
	}
	h := newProjectHome(t)
	size := func(paths int) int {
		s := snapshot.Snapshot{Window: snapshot.Window{Label: "2026-02-07", Days: 7}, ByProject: map[string]snapshot.ProjectCounts{}}
		for i := range paths {
			s.ByProject["/home/somebody/work/a-project-with-a-name-"+strconv.Itoa(i)] = full
		}
		path, err := snapshot.Save(h.paths(), s)
		if err != nil {
			t.Fatal(err)
		}
		return len(readFile(t, path))
	}
	if len(full.Known) != 10 {
		t.Errorf("known names %v", full.Known)
	}
	if n := size(100) - size(0); n > 200_000 {
		t.Errorf("%d bytes for 100 projects", n)
	} else {
		t.Logf("%d bytes for 100 projects with every label, %d for 8", n, size(8)-size(0))
	}
}
