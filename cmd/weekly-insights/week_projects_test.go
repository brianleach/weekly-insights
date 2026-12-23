package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/store"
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
	if !strings.Contains(readFile(t, filepath.Join(dir, "projects.html")), "directory not found, not judged") {
		t.Error("the page does not say the directory was not found")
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
	page := readFile(t, filepath.Join(dir, "projects.html"))
	if !strings.Contains(page, "<h2>"+alpha+"</h2>\n<p class=\"muted\">check failed: ") || !strings.Contains(page, "6 to 0") {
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
	// A file where the snapshot directory goes, so the snapshot cannot be saved.
	weekly := filepath.Join(w.root, "weekly")
	if err := os.RemoveAll(weekly); err != nil {
		t.Fatal(err)
	}
	writeFile(t, weekly, "")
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
	if _, err := os.Stat(filepath.Join(dir, "projects.html")); !os.IsNotExist(err) {
		t.Errorf("a page with no project fix: %v", err)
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
	sections, reason, err := weekProjectCheck(h.paths(), store.Config{}, h.reports(), projectNow)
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
	if strings.Contains(page, "<b>") || !strings.Contains(page, "/work/&lt;b&gt;it&#39;s</h2>") ||
		!strings.Contains(page, `/work/&lt;b&gt;it&#39;\&#39;&#39;s&#39;</pre>`) {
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
		return map[string]string{"coach-check": string(step), "coach.html": readFile(t, filepath.Join(dir, "coach.html")),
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
