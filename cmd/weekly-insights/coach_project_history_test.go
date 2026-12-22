package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
)

var (
	sleepChain   = failure{"Bash", `{"command":"sleep 60 && make"}`, "<tool_use_error>Blocked: sleep 60 followed by a command.</tool_use_error>"}
	unverifiable = failure{"Bash", `{"command":"cd x && make"}`, "<tool_use_error>This command is too complex to verify.</tool_use_error>"}
	// afterEnd is the window afterWeek falls in, the one a later run ranks.
	afterEnd = []string{"--end", "2026-01-24"}
)

// options are for applying and reverting at a fixed time, so records and
// verdicts share one clock.
func (h *projectHome) options(at time.Time) coach.Options {
	return coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Project: h.project,
		Label: "2026-01-10", Days: 7, Write: true, Now: at}
}

func (h *projectHome) applyAt(at time.Time, ps ...coach.Proposal) {
	h.t.Helper()
	out, err := coach.Apply(ps, h.options(at))
	if err != nil || len(out) != len(ps) {
		h.t.Fatalf("apply: %+v, %v", out, err)
	}
	for _, o := range out {
		if o.Note != "" {
			h.t.Fatalf("apply %s changed nothing: %s", o.ID, o.Note)
		}
	}
}

func (h *projectHome) revertAt(at time.Time, id string) {
	h.t.Helper()
	if _, err := coach.Revert(id, h.options(at)); err != nil {
		h.t.Fatal(err)
	}
}

func (h *projectHome) history(args ...string) (string, error) {
	var out bytes.Buffer
	err := cmdCoachHistory(&out, args)
	return out.String(), err
}

// later is coach --project over the window ending 2026-01-24.
func (h *projectHome) later(extra ...string) coach.Result {
	h.t.Helper()
	return h.coach(append(append([]string{"--project", h.project}, afterEnd...), extra...)...)
}

// ranking adds the sessions of a history that can move a rank: two R3
// patterns in the baseline window, gone in the later one, where a third R3
// pattern (base 6) and an R5 one (base 9) appear.
func (h *projectHome) ranking() {
	h.add(h.project, baseWeek, nil, editBeforeRead)
	h.add(h.project, baseWeek, nil, sleepChain)
	h.week(h.project, baseWeek, 8, 0)
	h.add(h.project, afterWeek, nil, unverifiable, missingPath)
	h.add(h.project, afterWeek, nil, missingPath)
	h.add(h.project, afterWeek, nil, missingPath)
	h.week(h.project, afterWeek, 7, 0)
}

// stickTwice applies both baseline R3 fixes and checks them: both stuck.
func (h *projectHome) stickTwice() {
	h.t.Helper()
	ps := byRule(h.coach("--project", h.project), coach.RuleHarness)
	if len(ps) != 2 {
		h.t.Fatalf("baseline R3 %+v", ps)
	}
	h.applyAt(projectApplied, ps...)
	vs := h.check(projectNow)
	if len(vs) != 2 || vs[0].Outcome != coach.OutcomeStuck || vs[1].Outcome != coach.OutcomeStuck {
		h.t.Fatalf("project check %+v", vs)
	}
}

// order is the ranked list as rule and score.
func order(r coach.Result) string {
	var out []string
	for _, p := range r.Proposals {
		out = append(out, fmt.Sprintf("%s %d", p.Rule, p.Score))
	}
	return strings.Join(out, ", ")
}

// TestCoachProjectLearnedRank lifts the third R3 fix above an R5 one with a
// higher base score because two R3 fixes stuck in this project, and shows
// that history in coach history --project.
func TestCoachProjectLearnedRank(t *testing.T) {
	h := newProjectHome(t)
	h.ranking()
	h.stickTwice()
	if got := order(h.later("--no-learn")); got != "R5 9, R3 6" {
		t.Errorf("--no-learn order %q", got)
	}
	res := h.later()
	if got := order(res); got != "R3 12, R5 9" {
		t.Fatalf("learned order %q", got)
	}
	l := res.Proposals[0].Learning
	if l == nil || l.State != coach.StateBoosted || l.Kind != "R3:project_claude_md" || l.FactorPct != 200 || l.KindTally.Stuck != 2 {
		t.Errorf("learning %+v", l)
	}
	if noted(res, "base score") {
		t.Errorf("notes %v", res.Notes)
	}

	before := lstree(t, h.home)
	out, err := h.history("--project", h.project)
	if err != nil || !strings.HasPrefix(out, "project "+h.project+"\nKIND ") ||
		!regexp.MustCompile(`(?m)^R3:project_claude_md +2 +2 +2 +0 +0 +0 +0 +0$`).MatchString(out) {
		t.Errorf("history: %v\n%s", err, out)
	}
	out, err = h.history("--project", h.project, "--json")
	var hist coach.History
	if jerr := json.Unmarshal([]byte(out), &hist); err != nil || jerr != nil || len(hist.Fixes) != 2 ||
		len(hist.Kinds) != 1 || hist.Kinds[0].Stuck != 2 {
		t.Fatalf("history --json: %v, %v\n%s", err, jerr, out)
	}
	for _, f := range hist.Fixes {
		if fmt.Sprint(f.WeeksProposed) != "[2026-01-10]" || f.WeeksIgnored != 0 {
			t.Errorf("weeks of %+v", f)
		}
	}
	if lstree(t, h.home) != before {
		t.Error("coach history --project changed the home")
	}
}

// TestCoachProjectLearnsAlone keeps the counts apart: another project's
// history, or the same one in the global files, moves nothing here.
func TestCoachProjectLearnsAlone(t *testing.T) {
	h := newProjectHome(t)
	h.ranking()
	other := *h
	other.project = filepath.Join(h.home, "work", "other")
	if err := os.MkdirAll(other.project, 0o700); err != nil {
		t.Fatal(err)
	}
	other.ranking()
	h.sessions = other.sessions
	other.stickTwice()
	if got := order(other.later()); got != "R3 12, R5 9" {
		t.Fatalf("the other project does not learn: %q", got)
	}
	unmoved := func(name string) {
		t.Helper()
		res := h.later()
		if got := order(res); got != "R5 9, R3 6" {
			t.Errorf("%s: order %q", name, got)
		}
		for _, p := range res.Proposals {
			if p.Learning == nil || p.Learning.State != coach.StateThinHistory || p.Learning.KindTally.Decided != 0 {
				t.Errorf("%s: %s learned %+v", name, p.Rule, p.Learning)
			}
		}
	}
	unmoved("another project")

	field := `,"project":"` + other.project + `"`
	for from, to := range map[string]string{
		filepath.Join(h.reports(), "coach", "applied.jsonl"): "applied.jsonl",
		other.projectChecks():                                "checks.jsonl",
	} {
		s := readFile(t, from)
		if !strings.Contains(s, field) {
			t.Fatalf("%s has no project field:\n%s", from, s)
		}
		writeFile(t, filepath.Join(h.reports(), "coach", to), strings.ReplaceAll(s, field, ""))
	}
	g := byRule(h.coach(afterEnd...), coach.RuleHarness)
	if len(g) != 1 || g[0].Learning == nil || g[0].Learning.State != coach.StateBoosted {
		t.Fatalf("the global run does not learn from the global files: %+v", g)
	}
	unmoved("the global files")
}

// TestCoachProjectSuppressed stands a fix down in the project that reverted
// it twice, and still applies it by ID.
func TestCoachProjectSuppressed(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	p := byRule(h.coach("--project", h.project), coach.RuleHarness)[0]
	for i := 0; i < 2; i++ {
		at := projectApplied.Add(time.Duration(i) * time.Hour)
		h.applyAt(at, p)
		h.revertAt(at.Add(time.Minute), p.ID)
	}
	text := func(extra ...string) string {
		t.Helper()
		out, err := captureStdout(t, func() error {
			return cmdCoach(h.args(append([]string{"--project", h.project}, extra...)...))
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := text(); !strings.Contains(out, "1 suppressed, see --all") || strings.Contains(out, p.ID) {
		t.Errorf("coach --project:\n%s", out)
	}
	if _, list, ok := strings.Cut(text("--all"), "suppressed:"); !ok || !strings.Contains(list, p.ID) ||
		!strings.Contains(list, "this fix was removed or reverted 2 times") {
		t.Errorf("--all:\n%s", list)
	}
	if ps := byRule(h.coach("--project", h.project, "--no-learn"), coach.RuleHarness); len(ps) != 1 {
		t.Errorf("--no-learn suppressed it: %+v", ps)
	}
	h.coach("--project", h.project)
	if out, err := h.apply("apply", p.ID, "--project", h.project); err != nil || !strings.Contains(out, "+++ b/CLAUDE.md") {
		t.Errorf("apply by ID: %v\n%s", err, out)
	}
}

// TestCoachProjectLiveVerdict lets a verdict speak only for the apply it
// judged, with and without the history.
func TestCoachProjectLiveVerdict(t *testing.T) {
	for _, c := range []struct {
		name string
		bad  int // tripping sessions in the judged window
		do   func(h *projectHome, p coach.Proposal, target string)
		// want is the outcome checked, status what the next run says.
		want, status string
		withVerdict  bool
	}{
		{"removed", 2, nil, coach.OutcomeRemoved, coach.StatusReapplySuggested, true},
		{"re-applied after removed", 2, func(h *projectHome, p coach.Proposal, _ string) {
			h.applyAt(projectNow.Add(time.Second), p)
		}, coach.OutcomeRemoved, coach.StatusAlreadyPresent, false},
		{"checked the instant it was applied", 2, func(h *projectHome, p coach.Proposal, target string) {
			h.applyAt(projectNow, p)
			writeFile(h.t, target, "# Demo app\n")
		}, coach.OutcomeRemoved, coach.StatusReapplySuggested, true},
		{"reverted after stuck", 0, func(h *projectHome, p coach.Proposal, _ string) {
			h.revertAt(projectNow.Add(time.Second), p.ID)
		}, coach.OutcomeStuck, coach.StatusNew, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newProjectHome(t)
			h.week(h.project, baseWeek, 10, 2)
			h.week(h.project, afterWeek, 10, c.bad)
			p := byRule(h.coach("--project", h.project), coach.RuleHarness)[0]
			_, target := h.applyProjectAt()
			if c.want == coach.OutcomeRemoved {
				writeFile(t, target, "# Demo app\n")
			}
			if vs := h.check(projectNow); len(vs) != 1 || vs[0].Outcome != c.want {
				t.Fatalf("check %+v", vs)
			}
			if c.do != nil {
				c.do(h, p, target)
			}
			for _, extra := range [][]string{nil, {"--no-learn"}} {
				next := byRule(h.coach(append([]string{"--project", h.project}, extra...)...), coach.RuleHarness)
				if len(next) != 1 || next[0].Status != c.status || (next[0].Verdict != nil) != c.withVerdict {
					t.Errorf("%v: %+v, want %s", extra, next, c.status)
					continue
				}
				if c.want == coach.OutcomeStuck && extra == nil &&
					!strings.Contains(next[0].Learning.Line(), "this fix was removed or reverted 1 time") {
					t.Errorf("learned: %s", next[0].Learning.Line())
				}
			}
		})
	}
}

// TestCmdCoachHistoryProject is the command with nothing applied, the
// directories it refuses, and the broken files it reports.
func TestCmdCoachHistoryProject(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	before := lstree(t, h.home)
	if out, err := h.history("--project", h.project); err != nil || out != "no applied fixes for project "+h.project+"\n" {
		t.Errorf("no records: %q, %v", out, err)
	}
	out, err := h.history("--project", h.project, "--json")
	if err != nil || !strings.Contains(out, `"fixes": []`) || !strings.Contains(out, `"kinds": []`) {
		t.Errorf("no records --json: %q, %v", out, err)
	}
	for dir, want := range map[string]string{"/": "is the filesystem root", h.claude: "is the Claude config directory"} {
		if _, err := h.history("--project", dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--project %s: %v", dir, err)
		}
	}
	if lstree(t, h.home) != before {
		t.Error("coach history --project changed the home")
	}

	h.applyProjectAt()
	h.check(projectNow)
	applied := filepath.Join(h.reports(), "coach", "applied.jsonl")
	proposals := filepath.Join(filepath.Dir(h.projectChecks()), "proposals-7d-2026-01-10.json")
	for _, path := range []string{applied, h.projectChecks(), proposals} {
		good := readFile(t, path)
		writeFile(t, path, "{\n")
		if out, err := h.history("--project", h.project); err == nil {
			t.Errorf("a broken %s was read as history:\n%s", filepath.Base(path), out)
		}
		writeFile(t, path, good)
	}
	if _, err := h.history("--project", h.project); err != nil {
		t.Errorf("restored: %v", err)
	}
}

// TestEmptyProjectFlagRefused: an unset variable must not turn a project
// command into the global one.
func TestEmptyProjectFlagRefused(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	id := byRule(h.coach(), coach.RuleHarness)[0].ID
	if _, err := h.apply("apply", id, "--write"); err != nil {
		t.Fatal(err)
	}
	other := byRule(h.coach(), coach.RuleShell)[0].ID
	before := lstree(t, h.home)
	for name, run := range map[string]func() error{
		"coach": func() error {
			_, err := captureStdout(t, func() error { return cmdCoach(h.args("--project", "")) })
			return err
		},
		"coach apply":   func() error { _, err := h.apply("apply", "--project", "", other, "--write"); return err },
		"coach revert":  func() error { _, err := h.apply("revert", id, "--project=", "--write"); return err },
		"coach check":   func() error { _, err := h.checkCmd("--project", ""); return err },
		"coach history": func() error { _, err := h.history("--project", ""); return err },
	} {
		if err := run(); err == nil || err.Error() != "--project needs a directory" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// checkCmd writes the config file it passes.
	if err := os.Remove(filepath.Join(h.home, "config.json")); err != nil {
		t.Fatal(err)
	}
	if lstree(t, h.home) != before {
		t.Error("a refused command wrote")
	}
}

// TestGlobalOutputUnchangedByProjectHistory runs the whole project loop, a
// learned run and coach history --project included, next to a judged global
// fix: every global command prints the same bytes and the global files hold
// the same ones.
func TestGlobalOutputUnchangedByProjectHistory(t *testing.T) {
	h := newProjectHome(t)
	h.ranking()
	g := byRule(h.coach(), coach.RuleHarness)[0]
	opt := h.options(projectApplied)
	opt.Project = ""
	if _, err := coach.Apply([]coach.Proposal{g}, opt); err != nil {
		t.Fatal(err)
	}
	p := h.paths()
	dir := filepath.Join(h.reports(), "coach")
	checks := filepath.Join(dir, "checks.jsonl")
	start := ""
	capture := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for name, extra := range map[string][]string{"coach": nil, "coach --json": {"--json"}, "coach --no-learn": {"--no-learn"}} {
			s, err := captureStdout(t, func() error { return cmdCoach(h.args(append(append([]string{}, afterEnd...), extra...)...)) })
			if err != nil {
				t.Fatal(err)
			}
			out[name] = s
			out[name+", saved"] = readFile(t, filepath.Join(dir, "proposals-7d-2026-01-24.json"))
		}
		for name, args := range map[string][]string{"coach history": nil, "coach history --json": {"--json"}} {
			s, err := h.history(args...)
			if err != nil {
				t.Fatal(err)
			}
			out[name] = s
		}
		vs, err := runCoachCheck(p, store.Config{}, h.reports(), h.claude, projectNow)
		if err != nil {
			t.Fatal(err)
		}
		out["coach check"] = coach.CheckText(vs)
		snaps, err := snapshot.List(p)
		if err != nil {
			t.Fatal(err)
		}
		notes, _ := json.Marshal(appliedNotes(h.reports(), snaps))
		out["appliedNotes"] = string(notes)
		out["checks.jsonl"] = readFile(t, checks)
		writeFile(t, checks, start)
		out["global CLAUDE.md"] = readFile(t, filepath.Join(h.claude, "CLAUDE.md"))
		return out
	}
	if _, err := runCoachCheck(p, store.Config{}, h.reports(), h.claude, projectNow); err != nil {
		t.Fatal(err)
	}
	start = readFile(t, checks)
	before := capture()
	if !strings.Contains(before["coach history"], g.ID) || !strings.Contains(before["coach --json"], `"R3:claude_md"`) {
		t.Fatalf("the global run has no history to move:\n%s\n%s", before["coach history"], before["coach --json"])
	}

	h.stickTwice()
	if got := order(h.later()); got != "R3 12, R5 9" {
		t.Fatalf("the project run learned nothing: %q", got)
	}
	if _, err := h.history("--project", h.project); err != nil {
		t.Fatal(err)
	}
	after := capture()
	for name, want := range before {
		if after[name] != want {
			t.Errorf("%s changed:\nbefore:\n%s\nafter:\n%s", name, want, after[name])
		}
	}
}
