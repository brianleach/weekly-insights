package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// week reads the real clock, so these fixes are proposed from the window
// ending three weeks ago and judged on the one ending a week ago.
type weekProjects struct {
	*projectHome
	base  time.Time
	files map[string]string // project name to the target recorded for its fix
}

func newWeekProjects(t *testing.T) *weekProjects {
	y, m, d := time.Now().UTC().AddDate(0, 0, -21).Date()
	return &weekProjects{projectHome: newProjectHome(t), base: time.Date(y, m, d, 0, 0, 0, 0, time.UTC), files: map[string]string{}}
}

// fix applies the read-before-edit fix to a project with 2 bad sessions of 10
// before it and bad of 10 after: 0 sticks, 5 regresses.
func (w *weekProjects) fix(name string, bad int) string {
	w.t.Helper()
	dir := filepath.Join(w.home, "work", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	w.week(dir, w.base.AddDate(0, 0, -2).Add(10*time.Hour), 10, 2)
	w.week(dir, w.base.AddDate(0, 0, 11).Add(10*time.Hour), 10, bad)
	label := w.base.Format("2006-01-02")
	ps := byRule(w.coach("--project", dir, "--end", label), coach.RuleHarness)
	if len(ps) != 1 {
		w.t.Fatalf("%s: proposals %+v", name, ps)
	}
	out, err := coach.Apply(ps, w.options(dir, label))
	if err != nil || len(out) != 1 {
		w.t.Fatalf("apply: %+v, %v", out, err)
	}
	w.files[name] = out[0].Path
	return dir
}

func (w *weekProjects) options(dir, label string) coach.Options {
	return coach.Options{ClaudeDir: w.claude, ReportsDir: w.reports(), Project: dir, Label: label, Days: 7,
		Write: true, Now: w.base.AddDate(0, 0, 1).Add(9 * time.Hour)}
}

func (w *weekProjects) end() string { return w.base.AddDate(0, 0, 14).Format("2006-01-02") }

// run is an offline week. It returns the bundle and its directory.
func (w *weekProjects) run(extra ...string) (weekBundle, string, error) {
	w.t.Helper()
	// The checks take the config's exclusions, which cover the temp home.
	cfg := filepath.Join(w.home, "config.json")
	writeFile(w.t, cfg, `{"exclude_project_globs":[]}`)
	stdout, err := captureStdout(w.t, func() error {
		return cmdWeek(append([]string{"--root", w.root, "--config", cfg, "--days", "7", "--end", w.end(),
			"--skip-insights", "--skip-extract"}, extra...))
	})
	dir := filepath.Dir(strings.TrimSpace(stdout))
	return readBundle(w.t, dir), dir, err
}

// weekArgs are the arguments that make coach --projects cover the same
// window with the same exclusions.
func (w *weekProjects) weekArgs() []string {
	return []string{"--root", w.root, "--config", filepath.Join(w.home, "config.json"), "--days", "7", "--end", w.end()}
}

func (w *weekProjects) checkLines(dir string) []string {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.reports(), "coach", "projects", coach.ProjectKey(dir), "checks.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func stepNamed(t *testing.T, m weekBundle, name string) weekStep {
	t.Helper()
	for _, s := range m.Steps {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no step %s in %+v", name, m.Steps)
	return weekStep{}
}

// pageSection is the page from the one heading of dir to the next heading.
func pageSection(t *testing.T, page, dir string) string {
	t.Helper()
	head := "<h2>" + html.EscapeString(dir) + "</h2>"
	if n := strings.Count(page, head); n != 1 {
		t.Fatalf("%d sections for %s, want one:\n%s", n, dir, page)
	}
	_, after, _ := strings.Cut(page, head)
	s, _, _ := strings.Cut(after, "<h2")
	return s
}

// TestWeekProjectsPageMatchesCoachProjects is the deciding test: the page has
// the projects of coach --projects in its order, with its numbers and first
// proposals, and every directory once.
func TestWeekProjectsPageMatchesCoachProjects(t *testing.T) {
	w := newWeekProjects(t)
	after := w.base.AddDate(0, 0, 11).Add(10 * time.Hour)
	beta := w.fix("beta", 5)
	alpha := w.repo("alpha")
	web := w.fix("alpha/web", 4)
	old := w.fix("old", 0)
	gamma, small := w.work("gamma"), w.work("small")
	for _, d := range []string{gamma, small} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4; i++ {
		w.add(gamma, after, nil, missingPath, editBeforeRead)
	}
	w.week(small, after, 1, 1)
	w.week(w.home, after, 2, 0)
	// Nothing ran in old this week, so only its verdict is left.
	metas, _ := filepath.Glob(filepath.Join(w.root, "session-meta", "*.json"))
	for _, m := range metas {
		b := readFile(t, m)
		if strings.Contains(b, `"`+old+`"`) && strings.Contains(b, after.Format("2006-01-02")) {
			if err := os.Remove(m); err != nil {
				t.Fatal(err)
			}
		}
	}
	proposals := func() string {
		names, _ := filepath.Glob(filepath.Join(w.reports(), "coach", "projects", "*", "*"))
		var out strings.Builder
		for _, n := range names {
			if filepath.Base(n) != "checks.jsonl" {
				fmt.Fprintf(&out, "%s\n%s\n", n, readFile(t, n))
			}
		}
		return out.String()
	}
	before := proposals()

	m, dir, err := w.run()
	if err != nil {
		t.Fatal(err)
	}
	if proposals() != before {
		t.Error("the run changed a project's proposals")
	}
	want := weekStep{Name: "projects", Status: "ok", Reason: "4 projects, 4 with something to change; 0 higher, 0 lower, 0 the same, 4 not compared", File: "projects.html"}
	if got := stepNamed(t, m, "projects"); got != want {
		t.Errorf("step %+v, want %+v", got, want)
	}
	if !strings.Contains(readFile(t, filepath.Join(dir, "index.html")), `<a href="projects.html">projects</a>`) {
		t.Error("index.html does not link the page from the step")
	}
	page := readFile(t, filepath.Join(dir, "projects.html"))

	out, err := captureStdout(t, func() error { return cmdCoach(append(w.weekArgs(), "--projects", "--json")) })
	if err != nil {
		t.Fatal(err)
	}
	var rep projectsReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	wantHeads := []string{}
	for _, r := range rep.Projects {
		if !r.Ranked {
			wantHeads = append(wantHeads, "Too few sessions read to rank (fewer than 3)")
		}
		wantHeads = append(wantHeads, r.Project)
		s := pageSection(t, page, r.Project)
		rate := "-"
		if r.Ranked {
			rate = fmt.Sprintf("%.2f", r.AvoidablePerSession)
		}
		for _, x := range []string{
			fmt.Sprintf("<b>%s avoidable failures per session</b> &middot; %s &middot; %d failed calls, %d avoidable",
				rate, plural(r.Sessions, "session", "sessions"), r.Failures, r.Avoidable),
			"<h3>" + r.Top.Title + " <span class=\"muted\">" + r.Top.ID + " " + r.Top.Rule + " &middot; " + r.Top.StatusText() + "</span></h3>",
			"<p>" + r.Top.Evidence.Summary() + "</p><pre>" + html.EscapeString(r.Top.Change) + "</pre>",
		} {
			if !strings.Contains(s, x) {
				t.Errorf("%s: no %q in\n%s", r.Project, x, s)
			}
		}
		if more := fmt.Sprintf("<p class=\"muted\">%d more to propose</p>", r.Proposals-1); strings.Contains(s, more) != (r.Proposals > 1) {
			t.Errorf("%s: %d proposals, section\n%s", r.Project, r.Proposals, s)
		}
	}
	wantHeads = append(wantHeads, "Fixes applied in other directories", old, "Sessions in no project")
	var heads []string
	for _, h := range regexp.MustCompile(`<h2[^>]*>(.*?)</h2>`).FindAllStringSubmatch(page, -1) {
		heads = append(heads, html.UnescapeString(h[1]))
	}
	if strings.Join(heads, "\n") != strings.Join(wantHeads, "\n") {
		t.Errorf("sections:\n%s\nwant:\n%s", strings.Join(heads, "\n"), strings.Join(wantHeads, "\n"))
	}
	if rep.Projects[0].Project != gamma || rep.Projects[0].Proposals != 2 || rep.Projects[1].Project != beta ||
		rep.Projects[1].Top.Status != coach.StatusReapplySuggested || rep.Projects[2].Project != alpha || rep.Projects[3].Project != small {
		t.Fatalf("the fixture does not cover the cases: %+v", rep.Projects)
	}
	if s := pageSection(t, page, beta); !strings.Contains(s, "6 to 15") || strings.Contains(s, "<p>In ") {
		t.Errorf("beta:\n%s", s)
	}
	if s := pageSection(t, page, alpha); !strings.Contains(s, "<p>In "+web+":</p>") || !strings.Contains(s, "6 to 12") ||
		!strings.Contains(s, "coach --project &#39;"+web+"&#39; --days 7 ") {
		t.Errorf("a fix in a subdirectory:\n%s", s)
	}
	if s := pageSection(t, page, old); !strings.Contains(s, "<table>") || strings.Contains(s, "<pre>") {
		t.Errorf("a project with no sessions:\n%s", s)
	}
	if !strings.Contains(page, "<p>2 sessions: "+w.home+" (2)</p>") {
		t.Error("the sessions in no project are not on the page")
	}

	// The printed command finds the proposal the page names, and saves it for
	// coach apply.
	line := html.UnescapeString(regexp.MustCompile(`<pre>weekly-insights (.*)</pre>`).FindStringSubmatch(pageSection(t, page, gamma))[1])
	argv, err := exec.Command("sh", "-c", `printf '%s\n' `+line).Output()
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(argv)), "\n")
	if _, err := captureStdout(t, func() error { return cmdCoach(args[1:]) }); err != nil {
		t.Fatalf("%q: %v", args, err)
	}
	if out, err := w.apply("apply", rep.Projects[0].Top.ID, "--project", gamma); err != nil || !strings.Contains(out, "dry run") {
		t.Errorf("coach apply after the printed command: %v\n%s", err, out)
	}
}

// steps runs the two project steps directly, through sel.
func (w *weekProjects) steps(sel selectFunc) projectsSteps {
	o := window.Options{Days: 7, End: w.base.AddDate(0, 0, 15).Add(-time.Second)}
	return runWeekProjects(w.paths(), o, sel, w.home, "t", " --days 7", time.Now().UTC())
}

// TestWeekProjectsLoadsMetadataOnce removes the metadata once it is read:
// both steps must still see every window.
func TestWeekProjectsLoadsMetadataOnce(t *testing.T) {
	w := newWeekProjects(t)
	beta := w.fix("beta", 5)
	sel := loadedOnce(w.paths())
	if _, err := sel(window.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(w.paths().SessionMeta()); err != nil {
		t.Fatal(err)
	}
	got := w.steps(sel)
	if got.checkErr != nil || got.rankErr != nil || got.checkReason != "1 fix in 1 project: 1 regressed" ||
		got.rankReason != "1 project, 1 with something to change; 0 higher, 0 lower, 0 the same, 1 not compared" || !strings.Contains(pageSection(t, got.page, beta), "6 to 15") {
		t.Errorf("%+v", got)
	}
}

func TestWeekProjectsHalvesFail(t *testing.T) {
	rankFails := func(w *weekProjects) {
		// The global checks.jsonl is read by the ranking only.
		writeFile(w.t, filepath.Join(w.reports(), "coach", "checks.jsonl"), "{\n")
	}
	checkFails := func(w *weekProjects) {
		if err := os.Remove(w.files["alpha/web"]); err != nil {
			w.t.Fatal(err)
		}
		if err := os.Mkdir(w.files["alpha/web"], 0o700); err != nil {
			w.t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name        string
		breaks      []func(*weekProjects)
		check, rank string // status of each step
		has, hasNot string
	}{
		{"ranking", []func(*weekProjects){rankFails}, "ok", "failed", "6 to 12", "avoidable failures per session"},
		{"check", []func(*weekProjects){checkFails}, "failed", "ok", "check failed: ", "6 to 12"},
		{"both", []func(*weekProjects){rankFails, checkFails}, "failed", "failed", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWeekProjects(t)
			w.repo("alpha")
			web := w.fix("alpha/web", 4)
			for _, b := range c.breaks {
				b(w)
			}
			m, dir, err := w.run()
			if err == nil {
				t.Error("week passed")
			}
			file := "projects.html"
			if c.has == "" {
				file = ""
			}
			check, rank := stepNamed(t, m, "project-check"), stepNamed(t, m, "projects")
			if check.Status != c.check || rank.Status != c.rank || check.File != file || rank.File != file {
				t.Errorf("steps %+v, %+v", check, rank)
			}
			if c.rank == "failed" && !strings.HasPrefix(rank.Reason, "ranking projects: ") {
				t.Errorf("reason %q", rank.Reason)
			}
			b, err := os.ReadFile(filepath.Join(dir, "projects.html"))
			if file == "" {
				if !os.IsNotExist(err) || strings.Contains(readFile(t, filepath.Join(dir, "index.html")), "projects.html") {
					t.Errorf("a page or a link with nothing to show: %v", err)
				}
				return
			}
			page := string(b)
			if err != nil || !strings.Contains(page, c.has) || strings.Contains(page, c.hasNot) {
				t.Errorf("%v, page:\n%s", err, page)
			}
			if c.rank == "failed" && (!strings.Contains(page, "The projects could not be ranked") ||
				!strings.Contains(pageSection(t, page, web), "<pre>weekly-insights coach --project ")) {
				t.Errorf("the page does not say the ranking is missing, or lost the command:\n%s", page)
			}
		})
	}
}

// TestWeekProjectsListingFails keeps the ranking when applied.jsonl is broken
// and only sessions in no project need no record from it.
func TestWeekProjectsListingFails(t *testing.T) {
	w := newWeekProjects(t)
	w.week(w.home, w.base.AddDate(0, 0, 11), 1, 0)
	if err := os.MkdirAll(filepath.Join(w.reports(), "coach"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(w.reports(), "coach", "applied.jsonl"), "{\n")
	got := w.steps(loadedOnce(w.paths()))
	if got.checkErr == nil || got.rankErr != nil || !strings.Contains(got.page, "Applied fixes could not be checked: ") ||
		!strings.Contains(got.page, "1 session: ") {
		t.Errorf("%+v", got)
	}
	load := errors.New("no <metadata>")
	if got := w.steps(func(window.Options) (window.Result, error) { return window.Result{}, load }); got.page != "" ||
		!errors.Is(got.rankErr, load) {
		t.Errorf("without metadata: %+v", got)
	}
}

func TestWeekProjectsEmptyWindow(t *testing.T) {
	w := newWeekProjects(t)
	m, dir, err := w.run()
	if err != nil {
		t.Fatal(err)
	}
	want := weekStep{Name: "projects", Status: "skipped", Reason: "no sessions in this window"}
	if got := stepNamed(t, m, "projects"); got != want {
		t.Errorf("step %+v, want %+v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "projects.html")); !os.IsNotExist(err) {
		t.Errorf("a page for an empty week: %v", err)
	}

	alpha := w.fix("alpha", 0)
	cfg := filepath.Join(w.home, "config.json")
	stdout, err := captureStdout(t, func() error {
		return cmdWeek([]string{"--root", w.root, "--config", cfg, "--end", w.base.AddDate(0, 0, 28).Format("2006-01-02"), "--skip-insights", "--skip-extract"})
	})
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Dir(strings.TrimSpace(stdout))
	want = weekStep{Name: "projects", Status: "ok", Reason: "no sessions in this window, applied fixes only", File: "projects.html"}
	if got := stepNamed(t, readBundle(t, dir), "projects"); got != want {
		t.Errorf("step %+v, want %+v", got, want)
	}
	page := readFile(t, filepath.Join(dir, "projects.html"))
	if !strings.Contains(page, "No sessions in this window.") || !strings.Contains(pageSection(t, page, alpha), "6 to 0") {
		t.Errorf("page:\n%s", page)
	}
}

// TestWeekCommandFlags makes the page's commands work later and elsewhere.
func TestWeekCommandFlags(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got, err := weekCommandFlags(commonFlags{days: 14, config: "it's.json", root: "data", includeScratch: true}, "2026-01-10")
	want := " --days 14 --end '2026-01-10' --config '" + wd + `/it'\''s.json' --root '` + wd + "/data' --include-scratch"
	if err != nil || got != want {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
	if got, _ := weekCommandFlags(commonFlags{days: 7}, "2026-01-10"); got != " --days 7 --end '2026-01-10'" {
		t.Errorf("no flags given: %q", got)
	}
}

func TestWeekChecksEveryProject(t *testing.T) {
	w := newWeekProjects(t)
	alpha, beta := w.fix("alpha", 0), w.fix("beta", 5)
	m, dir, err := w.run()
	if err != nil {
		t.Fatal(err)
	}
	want := weekStep{Name: "project-check", Status: "ok", Reason: "2 fixes in 2 projects: 1 regressed, 1 stuck", File: "projects.html"}
	if got := stepNamed(t, m, "project-check"); got != want {
		t.Errorf("step %+v, want %+v", got, want)
	}
	page := readFile(t, filepath.Join(dir, "projects.html"))
	a, b := strings.Index(page, "<h2>"+alpha+"</h2>"), strings.Index(page, "<h2>"+beta+"</h2>")
	if b < 0 || a < b {
		t.Errorf("sections at %d and %d, want the regressed project first:\n%s", a, b, page)
	}
	for _, s := range []string{"6 to 15", "6 to 0", "weekly-insights coach --project &#39;" + beta + "&#39;"} {
		if !strings.Contains(page, s) {
			t.Errorf("no %q on the page", s)
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "projects.html")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("projects.html: %v, %v", fi, err)
	}
	if !strings.Contains(readFile(t, filepath.Join(dir, "index.html")), `<a href="projects.html">project-check</a>`) {
		t.Error("index.html does not link the page")
	}
	for d, outcome := range map[string]string{alpha: "stuck", beta: "regressed"} {
		lines := w.checkLines(d)
		if len(lines) != 1 || !strings.Contains(lines[0], `"outcome":"`+outcome+`"`) {
			t.Errorf("%s checks %q, want one %s line", d, lines, outcome)
		}
	}
	next := byRule(w.coach("--project", beta, "--end", w.end()), coach.RuleHarness)
	if len(next) != 1 || next[0].Status != coach.StatusReapplySuggested {
		t.Errorf("next coach run %+v, want the fix marked %s", next, coach.StatusReapplySuggested)
	}
}

func TestWeekProjectDirectoryGone(t *testing.T) {
	w := newWeekProjects(t)
	alpha, beta := w.fix("alpha", 0), w.fix("beta", 0)
	if err := os.RemoveAll(beta); err != nil {
		t.Fatal(err)
	}
	m, dir, err := w.run()
	if err != nil {
		t.Fatal(err)
	}
	if s := stepNamed(t, m, "project-check"); s.Status != "ok" || s.Reason != "1 fix in 1 project: 1 stuck; 1 directory not found" {
		t.Errorf("step %+v", s)
	}
	if got := w.checkLines(beta); got != nil {
		t.Errorf("a verdict was written for a missing directory: %q", got)
	}
	s := pageSection(t, readFile(t, filepath.Join(dir, "projects.html")), beta)
	if !strings.Contains(s, "directory not found, not judged") || !strings.Contains(s, "directory not found, nothing proposed") ||
		strings.Contains(s, "<pre>") {
		t.Errorf("the page does not say the directory was not found, or suggests a fix:\n%s", s)
	}

	if err := os.RemoveAll(alpha); err != nil {
		t.Fatal(err)
	}
	m, _, err = w.run()
	if s := stepNamed(t, m, "project-check"); err != nil || s.Status != "ok" || s.Reason != "no fixes judged; 2 directories not found" {
		t.Errorf("step %+v, %v", s, err)
	}
}

func TestWeekProjectErrorDoesNotStopTheRest(t *testing.T) {
	w := newWeekProjects(t)
	alpha, beta, gone := w.fix("alpha", 0), w.fix("beta", 0), w.fix("gone", 0)
	w.fix("omega", 0)
	// A directory where the target was: unreadable, but not missing.
	for _, name := range []string{"alpha", "omega"} {
		if err := os.Remove(w.files[name]); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(w.files[name], 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	m, dir, err := w.run()
	if err == nil || !strings.Contains(err.Error(), "project-check") {
		t.Errorf("week returned %v, want the failed step", err)
	}
	s := stepNamed(t, m, "project-check")
	if s.Status != "failed" || s.File != "projects.html" ||
		!strings.HasPrefix(s.Reason, "1 of 4 projects checked; 1 directory not found: "+alpha+": ") {
		t.Errorf("step %+v", s)
	}
	if got := w.checkLines(beta); len(got) != 1 {
		t.Errorf("the project after the broken one: %q", got)
	}
	if got := w.checkLines(alpha); got != nil {
		t.Errorf("the broken project: %q", got)
	}
	// The ranking reads the same files, and keeps the other projects too.
	if s := stepNamed(t, m, "projects"); s.Status != "failed" || s.File != "projects.html" ||
		s.Reason != "4 projects, 0 with something to change; 0 higher, 0 lower, 0 the same, 4 not compared: 2 project(s) could not be read; see their rows" {
		t.Errorf("step %+v", s)
	}
	page := readFile(t, filepath.Join(dir, "projects.html"))
	if s := pageSection(t, page, alpha); !strings.Contains(s, "<p class=\"muted\">check failed: ") ||
		!strings.Contains(s, "could not be read: ") || !strings.Contains(page, "6 to 0") {
		t.Errorf("page:\n%s", page)
	}
	if !strings.Contains(readFile(t, filepath.Join(dir, "index.html")), `href="projects.html"`) {
		t.Error("index.html does not link the page of a failed step")
	}
}

func TestWeekProjectCheckReadsHomeWhateverOut(t *testing.T) {
	w := newWeekProjects(t)
	alpha := w.fix("alpha", 0)
	out := filepath.Join(w.home, "elsewhere")
	m, dir, err := w.run("--out", out)
	if err != nil {
		t.Fatal(err)
	}
	if s := stepNamed(t, m, "project-check"); s.Reason != "1 fix in 1 project: 1 stuck" {
		t.Errorf("step %+v", s)
	}
	if filepath.Dir(dir) != out {
		t.Errorf("bundle at %s, want it in %s", dir, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "projects.html")); err != nil {
		t.Error(err)
	}
	if got := w.checkLines(alpha); len(got) != 1 {
		t.Errorf("home checks %q, want one line", got)
	}
	if _, err := os.Stat(filepath.Join(out, "coach", "projects")); !os.IsNotExist(err) {
		t.Errorf("project verdicts under --out: %v", err)
	}
}

func TestWeekProjectCheckWithoutAnAggregate(t *testing.T) {
	w := newWeekProjects(t)
	w.fix("alpha", 0)
	// A link to nowhere where the snapshot directory goes: no week is saved, and
	// none can be.
	weekly := filepath.Join(w.root, "weekly")
	if err := os.RemoveAll(weekly); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(w.root, "nowhere"), weekly); err != nil {
		t.Fatal(err)
	}
	m, _, err := w.run()
	if err == nil {
		t.Error("week passed without a snapshot")
	}
	if s := stepNamed(t, m, "aggregate"); s.Status != "failed" {
		t.Fatalf("aggregate %+v", s)
	}
	if s := stepNamed(t, m, "project-check"); s.Status != "ok" || s.Reason != "1 fix in 1 project: 1 stuck" {
		t.Errorf("step %+v", s)
	}
}

func TestWeekProjectCheckSkipsRevertedFixes(t *testing.T) {
	w := newWeekProjects(t)
	alpha := w.fix("alpha", 0)
	recs, err := coach.ProjectRecords(w.reports(), alpha)
	if err != nil || len(recs) != 1 {
		t.Fatalf("records %+v, %v", recs, err)
	}
	if _, err := coach.Revert(recs[0].ID, w.options(alpha, "")); err != nil {
		t.Fatal(err)
	}
	m, dir, err := w.run()
	if err != nil {
		t.Fatal(err)
	}
	want := weekStep{Name: "project-check", Status: "skipped", Reason: "no applied project fixes"}
	if got := stepNamed(t, m, "project-check"); got != want {
		t.Errorf("step %+v, want %+v", got, want)
	}
	if s := pageSection(t, readFile(t, filepath.Join(dir, "projects.html")), alpha); strings.Contains(s, "Applied fixes") {
		t.Errorf("a reverted fix is on the page:\n%s", s)
	}
	if got := w.checkLines(alpha); got != nil {
		t.Errorf("a reverted fix was judged: %q", got)
	}
}

func TestWeekProjectCheckBrokenRecords(t *testing.T) {
	h := newProjectHome(t)
	if err := os.MkdirAll(filepath.Join(h.reports(), "coach"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(h.reports(), "coach", "applied.jsonl"), "{broken\n")
	sections, reason, err := weekProjectCheck(h.paths(), store.Config{}, loadedOnce(h.paths()), savedOnce(h.paths()), h.reports(), projectNow)
	if err == nil || sections != nil || reason != "listing applied project fixes" {
		t.Errorf("sections %+v, reason %q, error %v", sections, reason, err)
	}
}

func TestWeekEscapesProjectDirectory(t *testing.T) {
	w := newWeekProjects(t)
	w.fix("<b>it's", 5)
	_, dir, err := w.run()
	if err != nil {
		t.Fatal(err)
	}
	page := readFile(t, filepath.Join(dir, "projects.html"))
	if strings.Contains(page, "<b>it") || !strings.Contains(page, "/work/&lt;b&gt;it&#39;s</h2>") ||
		!strings.Contains(page, `/work/&lt;b&gt;it&#39;\&#39;&#39;s&#39; --days 7 `) {
		t.Errorf("page:\n%s", page)
	}
}

// TestWeekGlobalPagesIgnoreProjectFixes runs the same home with a global fix
// applied, before and after a project fix is recorded.
func TestWeekGlobalPagesIgnoreProjectFixes(t *testing.T) {
	w := newWeekProjects(t)
	alpha := w.fix("alpha", 5)
	label := w.base.Format("2006-01-02")
	ps := byRule(w.coach("--end", label), coach.RuleHarness)
	if len(ps) != 1 {
		t.Fatalf("global proposals %+v", ps)
	}
	applied := filepath.Join(w.reports(), "coach", "applied.jsonl")
	project := readFile(t, applied)
	if err := os.Remove(applied); err != nil {
		t.Fatal(err)
	}
	if _, err := coach.Apply(ps, w.options("", label)); err != nil {
		t.Fatal(err)
	}
	global := readFile(t, applied)
	pages := func() map[string]string {
		m, dir, err := w.run()
		if err != nil {
			t.Fatal(err)
		}
		step, _ := json.Marshal(stepNamed(t, m, "coach-check"))
		return map[string]string{"coach-check": string(step), "weekly.html": readFile(t, filepath.Join(dir, "weekly.html")), "coach.html": readFile(t, filepath.Join(dir, "coach.html")),
			"trend.html": readFile(t, filepath.Join(dir, "trend.html"))}
	}
	pages() // saves the window's snapshot, so the two compared runs start alike
	without := pages()
	if !strings.Contains(without["coach.html"], "<h2>Applied fixes</h2>") || !strings.Contains(without["coach-check"], "1 applied fixes checked") {
		t.Fatalf("no global verdict to compare: %s", without["coach-check"])
	}
	writeFile(t, applied, global+project)
	with := pages()
	if got := w.checkLines(alpha); len(got) != 1 {
		t.Fatalf("the project fix was not judged: %q", got)
	}
	for name := range without {
		if without[name] != with[name] {
			t.Errorf("%s changed with a project fix:\n%s\n%s", name, without[name], with[name])
		}
	}
}

// TestWeekProjectsTrend gives each project its word, or the reason it has
// none, the same in projects.html, coach --projects and its --json. "lost" is
// the deciding one: with last week's transcripts gone but their metadata
// cached, counting every session would turn "lower" into "higher".
func TestWeekProjectsTrend(t *testing.T) {
	w := newWeekProjects(t)
	at := w.base.AddDate(0, 0, 11).Add(10 * time.Hour)
	three := func(name string, counts ...[2]int) {
		if err := os.MkdirAll(w.work(name), 0o700); err != nil {
			t.Fatal(err)
		}
		for i, c := range counts {
			w.week(w.work(name), at.AddDate(0, 0, -7*(len(counts)-1-i)), c[0], c[1])
		}
	}
	three("up", [2]int{5, 1}, [2]int{4, 1}, [2]int{4, 2})
	three("down", [2]int{2, 2}, [2]int{4, 2}, [2]int{4, 1})
	// 204 over 204 sessions, then 201 over 200: both print as 1.00.
	three("same", [2]int{204, 68}, [2]int{200, 67})
	three("few", [2]int{4, 1}, [2]int{2, 0}, [2]int{4, 4})
	three("new", [2]int{3, 1})
	from := w.sessions
	three("lost", [2]int{5, 3}, [2]int{5, 2})

	type want struct{ text, page string }
	check := func(counts string, wants map[string]want) {
		t.Helper()
		m, dir, err := w.run()
		if err != nil {
			t.Fatal(err)
		}
		if got := stepNamed(t, m, "projects").Reason; !strings.HasSuffix(got, "; "+counts) {
			t.Errorf("reason %q, want it to end with %q", got, counts)
		}
		page := readFile(t, filepath.Join(dir, "projects.html"))
		if !strings.Contains(page, "<b>Against the week before: "+counts+".</b>") || strings.Contains(page, "<script") {
			t.Errorf("no %q at the top of\n%s", counts, page)
		}
		text, err := captureStdout(t, func() error { return cmdCoach(append(w.weekArgs(), "--projects")) })
		if err != nil {
			t.Fatal(err)
		}
		out, err := captureStdout(t, func() error { return cmdCoach(append(w.weekArgs(), "--projects", "--json")) })
		if err != nil {
			t.Fatal(err)
		}
		var rep projectsReport
		if err := json.Unmarshal([]byte(out), &rep); err != nil {
			t.Fatal(err)
		}
		if got := coach.TrendCounts(rep.Projects); got != counts || len(rep.Projects) != len(wants) {
			t.Errorf("rows of %d projects say %q, want %q", len(rep.Projects), got, counts)
		}
		if n := strings.Count(out, `"change": null`); n != strings.Count(out, `"change_reason"`) {
			t.Errorf("%d rows without a word and not as many reasons", n)
		}
		for _, r := range rep.Projects {
			x := wants[filepath.Base(r.Project)]
			if !strings.Contains(text, " to propose; "+x.text+"\n") {
				t.Errorf("%s: no %q in\n%s", r.Project, x.text, text)
			}
			s := pageSection(t, page, r.Project)
			if !strings.Contains(s, "<p>"+x.page+"</p>") {
				t.Errorf("%s: no %q in\n%s", r.Project, x.page, s)
			}
			if len(r.Trend.Windows) != 3 {
				t.Fatalf("%s: %d windows", r.Project, len(r.Trend.Windows))
			}
			for i, v := range r.Trend.Windows {
				rate := "-"
				if v.AvoidablePerSession != nil {
					rate = fmt.Sprintf("%.2f", *v.AvoidablePerSession)
				}
				end := w.base.AddDate(0, 0, 7*i)
				// The page shows every saved week in place of these windows.
				if row := fmt.Sprintf("<tr><td>%s .. %s</td><td>%d</td><td>%d</td><td>%d</td><td>%s</td></tr>",
					end.AddDate(0, 0, -7).Format("2006-01-02"), end.Format("2006-01-02"), v.Sessions, v.SessionsRead, v.Avoidable, rate); strings.Contains(s, row) {
					t.Errorf("%s: row %q of a window in\n%s", r.Project, row, s)
				}
			}
			if !strings.Contains(s, `<td data-label="Week">`+w.end()+`</td>`) || strings.Contains(s, "<th>Window</th>") {
				t.Errorf("%s: no saved week %s, or a table of windows, in\n%s", r.Project, w.end(), s)
			}
		}
	}
	wants := map[string]want{
		"up":   {"1.50 avoidable per session, higher (0.60, 0.75 the weeks before)", "<b>higher</b> than the week before"},
		"down": {"0.75 avoidable per session, lower (- from 2 sessions, 1.50 the weeks before)", "<b>lower</b> than the week before"},
		"same": {"1.00 avoidable per session, same (- from 0 sessions, 1.00 the weeks before)", "<b>the same</b> as the week before"},
		"few": {"3.00 avoidable per session, not compared: 2 sessions last week (0.75, - from 2 sessions the weeks before)",
			"not compared with the week before: 2 sessions last week"},
		"new": {"1.00 avoidable per session, not compared: 0 sessions last week (- from 0 sessions, - from 0 sessions the weeks before)",
			"not compared with the week before: 0 sessions last week"},
		"lost": {"1.20 avoidable per session, lower (- from 0 sessions, 1.80 the weeks before)", "<b>lower</b> than the week before"},
	}
	check("1 higher, 2 lower, 1 the same, 2 not compared", wants)
	w.loseTranscripts(from, from+5)
	wants["lost"] = want{"1.20 avoidable per session, not compared: transcripts missing for 5 of 5 sessions last week (- from 0 sessions, - from 5 sessions the weeks before)",
		"not compared with the week before: transcripts missing for 5 of 5 sessions last week"}
	check("1 higher, 1 lower, 1 the same, 3 not compared", wants)
}
