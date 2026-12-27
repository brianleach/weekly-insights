package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
)

// The windows of a project fix proposed from the one ending 2026-01-10 and
// applied on the 11th: the one ending the 17th had already started, so the
// first judged ends on the 24th, complete at projectNow.
var (
	projectApplied = time.Date(2026, 1, 11, 9, 0, 0, 0, time.UTC)
	projectNow     = time.Date(2026, 1, 25, 0, 0, 0, 0, time.UTC)
	baseWeek       = time.Date(2026, 1, 8, 10, 0, 0, 0, time.UTC)
	openWeek       = time.Date(2026, 1, 14, 10, 0, 0, 0, time.UTC)
	afterWeek      = time.Date(2026, 1, 20, 10, 0, 0, 0, time.UTC)
)

// week adds n sessions in project at start, the first bad of them tripping
// the read-before-edit guardrail three times each.
func (h *projectHome) week(project string, start time.Time, n, bad int) {
	h.t.Helper()
	for i := 0; i < n; i++ {
		if i < bad {
			h.add(project, start, nil, editBeforeRead)
		} else {
			h.add(project, start, nil)
		}
	}
}

func (h *projectHome) reports() string { return filepath.Join(h.home, "claude-weekly-insights") }

// dropLock takes away all that a refused --write may leave.
func (h *projectHome) dropLock() {
	h.t.Helper()
	if err := os.Remove(filepath.Join(h.reports(), "coach", "lock")); err != nil {
		h.t.Fatal(err)
	}
}

func (h *projectHome) paths() store.Paths {
	h.t.Helper()
	p, err := store.DefaultPaths()
	if err != nil {
		h.t.Fatal(err)
	}
	p.Root = h.root
	return p
}

func (h *projectHome) projectChecks() string {
	return filepath.Join(h.reports(), "coach", "projects", coach.ProjectKey(h.project), "checks.jsonl")
}

// applyProjectAt proposes the R3 fix from the window ending 2026-01-10 and
// applies it at projectApplied. It returns the ID and the target recorded.
func (h *projectHome) applyProjectAt() (id, target string) {
	h.t.Helper()
	ps := byRule(h.coach("--project", h.project), coach.RuleHarness)
	if len(ps) != 1 {
		h.t.Fatalf("project proposals %+v", ps)
	}
	out, err := coach.Apply(ps, coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Project: h.project,
		Label: "2026-01-10", Days: 7, Write: true, Now: projectApplied})
	if err != nil || len(out) != 1 {
		h.t.Fatalf("apply: %+v, %v", out, err)
	}
	return ps[0].ID, out[0].Path
}

func (h *projectHome) check(now time.Time) []coach.Verdict {
	h.t.Helper()
	vs, err := runCoachCheckProject(h.paths(), store.Config{}, loadedOnce(h.paths()), savedOnce(h.paths()), h.reports(), h.project, now)
	if err != nil {
		h.t.Fatal(err)
	}
	return vs
}

// checkCmd runs the command itself, on the real clock.
func (h *projectHome) checkCmd(args ...string) (string, error) {
	h.t.Helper()
	cfg := filepath.Join(h.home, "config.json")
	writeFile(h.t, cfg, `{"exclude_project_globs":[]}`)
	var out bytes.Buffer
	err := cmdCoachCheck(&out, append([]string{"--root", h.root, "--config", cfg, "--claude-dir", h.claude}, args...))
	return out.String(), err
}

// TestCoachCheckProjectOutcomes reaches every outcome for a project fix, and
// what the next project run makes of it.
func TestCoachCheckProjectOutcomes(t *testing.T) {
	unmanaged := func(t *testing.T, target string) { writeFile(t, target, "# Demo app\n") }
	deleted := func(t *testing.T, target string) {
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name        string
		base        int // sessions in the baseline window, 2 of them bad
		after, bad  int
		now         time.Time
		edit        func(*testing.T, string)
		want        string
		reason      string
		weeks       int
		nextStatus  string // of the same fix in the next project run, "" when dropped
		withVerdict bool
	}{
		{"not_yet", 10, 10, 4, projectNow.Add(-2 * time.Second), nil, coach.OutcomeNotYet,
			"no complete 7d window since it was applied", 0, coach.StatusAlreadyPresent, false},
		{"removed", 10, 10, 0, projectNow, unmanaged, coach.OutcomeRemoved,
			"CLAUDE.md no longer has its comment or its block", 1, coach.StatusReapplySuggested, true},
		{"target deleted", 10, 10, 0, projectNow, deleted, coach.OutcomeRemoved,
			"CLAUDE.md no longer has its comment or its block", 1, coach.StatusReapplySuggested, true},
		{"stuck", 10, 10, 0, projectNow, nil, coach.OutcomeStuck, "6 to 0", 1, "", false},
		{"holding", 10, 10, 2, projectNow, nil, coach.OutcomeHolding, "6 to 6", 1, coach.StatusAlreadyPresent, false},
		{"regressed", 10, 10, 4, projectNow, nil, coach.OutcomeRegressed, "6 to 12", 1, coach.StatusReapplySuggested, true},
		{"too few sessions after", 10, 9, 0, projectNow, nil, coach.OutcomeUnmeasurable,
			"window 2026-01-24 has 9 substantive sessions, fewer than 10", 1, coach.StatusAlreadyPresent, false},
		{"too few sessions before", 9, 10, 0, projectNow, nil, coach.OutcomeUnmeasurable,
			"window 2026-01-10 has 9 substantive sessions, fewer than 10", 1, coach.StatusAlreadyPresent, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newProjectHome(t)
			h.week(h.project, baseWeek, c.base, 2)
			// The window open at the apply is never judged.
			h.week(h.project, openWeek, 10, 9)
			h.week(h.project, afterWeek, c.after, c.bad)
			id, target := h.applyProjectAt()
			if want := resolved(t, filepath.Join(h.project, "CLAUDE.md")); target != want {
				t.Fatalf("target %s, want %s", target, want)
			}
			if c.edit != nil {
				c.edit(t, target)
			}
			snaps := tree(t, filepath.Join(h.root, "weekly"))
			vs := h.check(c.now)
			t.Logf("project check:\n%s", coach.CheckText(vs))
			if len(vs) != 1 {
				t.Fatalf("verdicts %+v", vs)
			}
			v := vs[0]
			if v.ID != id || v.Outcome != c.want || !strings.Contains(v.Reason, c.reason) || v.Weeks != c.weeks {
				t.Errorf("verdict %+v, want %s (%s) over %d windows", v, c.want, c.reason, c.weeks)
			}
			if v.Project != h.project || !v.CheckedAt.Equal(c.now) || !v.AppliedAt.Equal(projectApplied) {
				t.Errorf("project %q, checked %v, applied %v", v.Project, v.CheckedAt, v.AppliedAt)
			}
			if got := tree(t, filepath.Join(h.root, "weekly")); len(got) != len(snaps) {
				t.Errorf("snapshots were saved: %v", got)
			}

			next := byRule(h.coach("--project", h.project), coach.RuleHarness)
			if c.nextStatus == "" {
				if len(next) != 0 {
					t.Errorf("a stuck fix is proposed again: %+v", next)
				}
				return
			}
			if len(next) != 1 || next[0].ID != id || next[0].Status != c.nextStatus {
				t.Fatalf("next project run %+v, want status %s", next, c.nextStatus)
			}
			if got := next[0].Verdict; (got != nil) != c.withVerdict || (got != nil && got.Outcome != c.want) {
				t.Errorf("verdict on the proposal: %+v", got)
			}
		})
	}
}

// TestCoachCheckProjectIsolation judges a project fix from the project's
// sessions and target alone: neither another project's sessions nor the
// global CLAUDE.md move the verdict.
func TestCoachCheckProjectIsolation(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 2)
	h.applyProjectAt()
	line := func() string {
		vs := h.check(projectNow)
		b, _ := json.Marshal(vs)
		return string(b)
	}
	want := line()
	if !strings.Contains(want, `"outcome":"holding"`) {
		t.Fatal(want)
	}
	h.week(filepath.Join(h.home, "work", "other"), afterWeek, 12, 12)
	h.week(h.project+"-other", afterWeek, 12, 12)
	if got := line(); got != want {
		t.Errorf("other projects' sessions changed the verdict:\n%s\n%s", want, got)
	}
	// The global file holding the whole block does not stand in for the target.
	target := filepath.Join(h.project, "CLAUDE.md")
	block := readFile(t, target)
	writeFile(t, filepath.Join(h.claude, "CLAUDE.md"), block)
	if got := line(); got != want {
		t.Errorf("the global CLAUDE.md changed the verdict:\n%s\n%s", want, got)
	}
	writeFile(t, target, "# Demo app\n")
	if got := h.check(projectNow)[0]; got.Outcome != coach.OutcomeRemoved {
		t.Errorf("the global CLAUDE.md stood in for the target: %+v", got)
	}
}

// TestCoachCheckProjectReadsRecordedTarget judges the file the record names,
// not what DIR/CLAUDE.md is now, and returns a read error that is not a
// missing file.
func TestCoachCheckProjectReadsRecordedTarget(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 2)
	dir := h.project
	link := filepath.Join(h.home, "work", "link-app")
	if err := os.Rename(dir, dir+"-v1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+"-v1", dir); err != nil {
		t.Fatal(err)
	}
	_, target := h.applyProjectAt()
	if err := os.MkdirAll(link, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(link, dir); err != nil {
		t.Fatal(err)
	}
	if v := h.check(projectNow)[0]; v.Outcome != coach.OutcomeHolding || !v.Present {
		t.Errorf("DIR re-pointed after the apply: %+v", v)
	}

	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, h.projectChecks())
	if vs, err := runCoachCheckProject(h.paths(), store.Config{}, loadedOnce(h.paths()), savedOnce(h.paths()), h.reports(), h.project, projectNow); err == nil {
		t.Errorf("an unreadable target was judged: %+v", vs)
	}
	if readFile(t, h.projectChecks()) != before {
		t.Error("a failed check appended a verdict")
	}
}

// TestCoachCheckProjectWhichFixes judges only the active fixes of the project
// asked for, and turns a record with no usable label into a verdict.
func TestCoachCheckProjectWhichFixes(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	other := *h
	other.project = filepath.Join(h.home, "work", "other")
	if err := os.MkdirAll(other.project, 0o700); err != nil {
		t.Fatal(err)
	}
	id, _ := h.applyProjectAt()
	oid, _ := other.applyProjectAt()
	if vs := h.check(projectNow); len(vs) != 1 || vs[0].ID != id {
		t.Errorf("project check %+v, want only %s", vs, id)
	}
	if vs := other.check(projectNow); len(vs) != 1 || vs[0].ID != oid {
		t.Errorf("other project's check %+v, want only %s", vs, oid)
	}
	if _, err := h.apply("revert", id, "--project", h.project, "--write"); err != nil {
		t.Fatal(err)
	}
	if vs := h.check(projectNow); len(vs) != 0 {
		t.Errorf("a reverted fix was judged: %+v", vs)
	}

	applied := filepath.Join(h.reports(), "coach", "applied.jsonl")
	writeFile(t, applied, strings.ReplaceAll(readFile(t, applied), `"label":"2026-01-10",`, ""))
	vs := other.check(projectNow)
	if len(vs) != 1 || vs[0].ID != oid || vs[0].Rule != coach.RuleHarness || vs[0].Title == "" || vs[0].Project != other.project ||
		vs[0].Outcome != coach.OutcomeUnmeasurable || !strings.Contains(vs[0].Reason, `label "" is not a date`) {
		t.Errorf("a record with no label: %+v", vs)
	}
}

// TestCmdCoachCheckProject is the CLI path: nothing to judge, the header and
// table, --json, one appended line per run in the project's own file, and the
// refusals.
func TestCmdCoachCheckProject(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	none := "no applied fixes for project " + h.project + "\n"
	for want, args := range map[string][]string{none: {"--project", h.project}, "[]\n": {"--project", h.project, "--json"}} {
		if out, err := h.checkCmd(args...); err != nil || out != want {
			t.Errorf("%v: %q, %v, want %q", args, out, err, want)
		}
	}
	if _, err := os.Stat(h.projectChecks()); !os.IsNotExist(err) {
		t.Fatalf("a check of nothing wrote checks.jsonl: %v", err)
	}

	// Applied now, so no window since is complete on the real clock.
	id := h.projectFixID()
	if _, err := h.apply("apply", id, "--project", h.project, "--write"); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(h.reports(), "coach", "checks.jsonl")
	writeFile(t, global, `{"id":"aaaaaaaaaaaa","outcome":"holding"}`+"\n")
	before := lstree(t, filepath.Join(h.home, "work")) + lstree(t, h.claude) + lstree(t, global)
	out, err := h.checkCmd("--project", h.project)
	if err != nil || !strings.HasPrefix(out, "project "+h.project+"\nID ") || !strings.Contains(out, id) ||
		!strings.Contains(out, coach.OutcomeNotYet) {
		t.Errorf("check: %v\n%s", err, out)
	}
	first := readFile(t, h.projectChecks())
	out, err = h.checkCmd("--project", h.project, "--json")
	var vs []coach.Verdict
	if jerr := json.Unmarshal([]byte(out), &vs); err != nil || jerr != nil || len(vs) != 1 || vs[0].Project != h.project {
		t.Errorf("--json: %v, %v\n%s", err, jerr, out)
	}
	all := readFile(t, h.projectChecks())
	if !strings.HasPrefix(all, first) || strings.Count(all, "\n") != 2 ||
		strings.Count(all, `"project":"`+h.project+`"`) != 2 {
		t.Errorf("checks.jsonl:\n%s", all)
	}
	for p, want := range map[string]os.FileMode{h.projectChecks(): 0o600, filepath.Dir(h.projectChecks()): 0o700} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", p, fi, err)
		}
	}
	if after := lstree(t, filepath.Join(h.home, "work")) + lstree(t, h.claude) + lstree(t, global); after != before {
		t.Errorf("a project check wrote elsewhere:\n%s\n%s", before, after)
	}

	for dir, want := range map[string]string{"/": "is the filesystem root", h.claude: "is the Claude config directory"} {
		if _, err := h.checkCmd("--project", dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--project %s: %v", dir, err)
		}
	}
	writeFile(t, h.projectChecks(), "{\n")
	if _, err := captureStdout(t, func() error { return cmdCoach(h.args("--project", h.project)) }); err == nil {
		t.Error("coach --project ignored a broken checks.jsonl")
	}
}

// TestGlobalOutputUnchangedByProjectVerdicts checks a project fix twice next
// to a judged global one: every global reader prints the same bytes, and a
// global check started from the same file appends the same line.
func TestGlobalOutputUnchangedByProjectVerdicts(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 4)
	h.week(filepath.Join(h.home, "work", "other"), baseWeek, 2, 2)
	gid := byRule(h.coach(), coach.RuleHarness)[0].ID
	if _, err := h.apply("apply", gid, "--write"); err != nil {
		t.Fatal(err)
	}
	p := h.paths()
	checks := filepath.Join(h.reports(), "coach", "checks.jsonl")
	runGlobal := func() []coach.Verdict {
		t.Helper()
		vs, err := runCoachCheck(p, store.Config{}, h.reports(), h.claude, projectNow)
		if err != nil {
			t.Fatal(err)
		}
		return vs
	}
	runGlobal()
	start := readFile(t, checks)
	capture := func() []string {
		t.Helper()
		text, err := captureStdout(t, func() error { return cmdCoach(h.args()) })
		if err != nil {
			t.Fatal(err)
		}
		j, err := captureStdout(t, func() error { return cmdCoach(h.args("--json")) })
		if err != nil {
			t.Fatal(err)
		}
		var hist bytes.Buffer
		if err := cmdCoachHistory(&hist, nil); err != nil {
			t.Fatal(err)
		}
		snaps, err := snapshot.List(p)
		if err != nil {
			t.Fatal(err)
		}
		notes, _ := json.Marshal(appliedNotes(h.reports(), snaps))
		vs := runGlobal()
		vj, _ := json.Marshal(vs)
		appended := readFile(t, checks)
		writeFile(t, checks, start)
		return []string{text, j, hist.String(), string(notes), coach.CheckText(vs), string(vj), appended}
	}
	before := capture()
	if !strings.Contains(before[2], gid) || !strings.Contains(before[4], gid) || strings.Contains(before[5], `"project"`) {
		t.Fatalf("the global fix is not in history and check:\n%s\n%s", before[2], before[5])
	}
	pid, _ := h.applyProjectAt()
	for i := 0; i < 2; i++ {
		if vs := h.check(projectNow); len(vs) != 1 || vs[0].ID != pid || vs[0].Outcome != coach.OutcomeRegressed {
			t.Fatalf("project check %+v", vs)
		}
	}
	if readFile(t, checks) != start {
		t.Error("a project check changed the global checks.jsonl")
	}
	after := capture()
	for i, name := range []string{"coach", "coach --json", "coach history", "appliedNotes", "coach check", "coach check --json", "checks.jsonl"} {
		if after[i] != before[i] {
			t.Errorf("%s changed:\nbefore:\n%s\nafter:\n%s", name, before[i], after[i])
		}
	}
}
