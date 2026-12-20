package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/window"
)

// projectHome is a synthetic home for coach --project: a usage-data tree, a
// global CLAUDE.md and settings.json, and a project directory with no
// CLAUDE.md. Sessions are added with add.
type projectHome struct {
	t        *testing.T
	home     string
	claude   string
	root     string
	project  string
	sessions int
}

func newProjectHome(t *testing.T) *projectHome {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	h := &projectHome{t: t, home: home, claude: filepath.Join(home, ".claude"),
		project: filepath.Join(home, "work", "demo-app")}
	h.root = filepath.Join(h.claude, "usage-data")
	for _, d := range []string{filepath.Join(h.root, "session-meta"), filepath.Join(h.root, "weekly"),
		filepath.Join(h.root, "weekly-facets"), filepath.Join(h.claude, "projects", "-work"), h.project} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(h.claude, "CLAUDE.md"), "# Mine\n")
	writeFile(t, filepath.Join(h.claude, "settings.json"), `{"permissions":{"allow":["Bash(make:*)"]}}`)
	// A saved global snapshot for the window: a project run must not read it.
	b, _ := json.Marshal(snapshot.Snapshot{Window: snapshot.Window{Label: "2026-01-10", Days: 7},
		Sessions: snapshot.Sessions{Substantive: 40}})
	writeFile(t, filepath.Join(h.root, "weekly", snapshot.FileName("2026-01-10", 7)), string(b))
	return h
}

// failure is one failed tool call in a transcript.
type failure struct{ tool, input, text string }

var (
	editBeforeRead = failure{"Edit", `{"file_path":"/work/a.go"}`, "<tool_use_error>File has not been read yet. Read it first.</tool_use_error>"}
	deniedStatus   = failure{"Bash", `{"command":"git status"}`, "Permission for this action has been denied by the auto mode classifier. Reason: [Scope]"}
	deniedRemove   = failure{"Bash", `{"command":"rm -rf build"}`, "Permission for this action has been denied by the auto mode classifier. Reason: [Scope]"}
	missingPath    = failure{"Bash", `{"command":"ls missing"}`, "ls: missing: No such file or directory"}
)

// add writes one substantive session in project at start, with each
// failure three times in its transcript and the given friction facets.
func (h *projectHome) add(project string, start time.Time, friction map[string]int, fails ...failure) {
	h.t.Helper()
	h.sessions++
	id := fmt.Sprintf("%08x-1111-4111-8111-111111111111", h.sessions)
	var lines []string
	n := 0
	for i := 0; i < 3; i++ {
		for _, f := range fails {
			n++
			lines = append(lines,
				fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t%d","name":%q,"input":%s}]}}`, n, f.tool, f.input),
				fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t%d","is_error":true,"content":%q}]}}`, n, f.text))
		}
	}
	meta := fmt.Sprintf(`{"session_id":%q,"project_path":%q,"start_time":%q,"duration_minutes":30,"user_message_count":10}`,
		id, project, start.Format(time.RFC3339))
	writeFile(h.t, filepath.Join(h.root, "session-meta", id+".json"), meta)
	writeFile(h.t, filepath.Join(h.claude, "projects", "-work", id+".jsonl"), strings.Join(lines, "\n")+"\n")
	if friction != nil {
		b, _ := json.Marshal(map[string]any{"session_id": id, "friction_counts": friction, "outcome": "fully_achieved"})
		writeFile(h.t, filepath.Join(h.root, "weekly-facets", id+".json"), string(b))
	}
}

func (h *projectHome) args(extra ...string) []string {
	// The temp home sits under the default scratch exclusions, so they are
	// off; the project filter is what is under test.
	return append([]string{"--root", h.root, "--days", "7", "--end", "2026-01-10", "--claude-dir", h.claude,
		"--include-scratch"}, extra...)
}

func (h *projectHome) coach(extra ...string) coach.Result {
	h.t.Helper()
	out, err := captureStdout(h.t, func() error { return cmdCoach(h.args(append(extra, "--json")...)) })
	if err != nil {
		h.t.Fatalf("coach %v: %v", extra, err)
	}
	var r coach.Result
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		h.t.Fatalf("coach %v: %v\n%s", extra, err, out)
	}
	return r
}

// standard adds the fixture most tests share: a session in the project that
// trips the read-before-edit guardrail and two classifier denials, one in a
// subdirectory, one in a sibling whose path only shares the prefix, and one
// elsewhere that trips the same guardrail and a missing-path shell error.
func (h *projectHome) standard() {
	at := time.Date(2026, 1, 8, 10, 0, 0, 0, time.UTC)
	h.add(h.project, at, nil, editBeforeRead, deniedStatus, deniedRemove)
	h.add(filepath.Join(h.project, "web"), at, nil)
	h.add(h.project+"-other", at, nil)
	h.add(filepath.Join(h.home, "work", "other"), at, nil, editBeforeRead, missingPath)
}

func byRule(r coach.Result, rule string) []coach.Proposal {
	var out []coach.Proposal
	for _, p := range r.Proposals {
		if p.Rule == rule {
			out = append(out, p)
		}
	}
	return out
}

func noted(r coach.Result, want string) bool {
	for _, n := range r.Notes {
		if strings.Contains(n, want) {
			return true
		}
	}
	return false
}

// TestCoachProjectProposes compares a global run with a project run over the
// same sessions: the project run reads only the project's sessions and
// failures, retargets to the project's CLAUDE.md under new IDs, drops the
// allow rule and stands R2 down on the project's own windows.
func TestCoachProjectProposes(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	before := tree(t, filepath.Join(h.root, "weekly"))
	project := tree(t, h.project)

	global := h.coach()
	g := byRule(global, coach.RuleHarness)
	if len(g) != 1 || g[0].Target != coach.TargetClaudeMD || g[0].Project != "" || g[0].Evidence.Count != 6 {
		t.Fatalf("global R3 %+v", g)
	}
	if len(byRule(global, coach.RuleShell)) != 1 {
		t.Fatalf("global R5 missing: %+v", global.Proposals)
	}

	res := h.coach("--project", h.project)
	if res.Project != h.project {
		t.Errorf("result project %q", res.Project)
	}
	p := byRule(res, coach.RuleHarness)
	if len(p) != 1 || p[0].Target != coach.TargetProjectClaudeMD || p[0].Project != h.project || p[0].Evidence.Count != 3 {
		t.Fatalf("project R3 %+v", p)
	}
	if p[0].ID == g[0].ID {
		t.Errorf("project and global R3 share ID %s", p[0].ID)
	}
	if s := byRule(res, coach.RuleShell); len(s) != 0 {
		t.Errorf("a pattern only outside the project was proposed: %+v", s)
	}
	for _, q := range res.Proposals {
		if q.Target != coach.TargetProjectClaudeMD || q.Project != h.project {
			t.Errorf("not a project proposal: %+v", q)
		}
	}
	r4 := byRule(res, coach.RuleDenied)
	if len(r4) != 1 || !strings.Contains(r4[0].Change, "rm") {
		t.Errorf("project R4 %+v", r4)
	}
	for _, want := range []string{
		"R4 allow rules stay in the global settings.json; run coach without --project for them",
		"ranked by base score: no history is kept for project fixes yet",
		"R2 stood down: project window 2025-12-27 under " + h.project,
	} {
		if !noted(res, want) {
			t.Errorf("no note %q in %v", want, res.Notes)
		}
	}
	if after := tree(t, filepath.Join(h.root, "weekly")); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("snapshot directory changed: %v", after)
	}
	if after := tree(t, h.project); fmt.Sprint(after) != fmt.Sprint(project) {
		t.Errorf("project directory changed: %v", after)
	}

	out, err := captureStdout(t, func() error { return cmdCoach(h.args("--project", h.project)) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  project " + h.project + "  2 sessions in project, 2 in other projects",
		"target:   project_claude_md (" + filepath.Join(h.project, "CLAUDE.md") + ")",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("text output lacks %q:\n%s", want, out)
		}
	}
}

// TestCoachProjectAlreadyPresent marks a fix present from the project's
// CLAUDE.md and from the global one.
func TestCoachProjectAlreadyPresent(t *testing.T) {
	line := "- Read a file before editing or overwriting it.\n"
	for _, where := range []string{"project", "global"} {
		t.Run(where, func(t *testing.T) {
			h := newProjectHome(t)
			h.standard()
			file := filepath.Join(h.project, "CLAUDE.md")
			if where == "global" {
				file = filepath.Join(h.claude, "CLAUDE.md")
			}
			writeFile(t, file, "# Rules\n\n"+line)
			p := byRule(h.coach("--project", h.project), coach.RuleHarness)
			if len(p) != 1 || p[0].Status != coach.StatusAlreadyPresent {
				t.Errorf("R3 %+v", p)
			}
		})
	}
	h := newProjectHome(t)
	h.standard()
	if p := byRule(h.coach("--project", h.project), coach.RuleHarness); len(p) != 1 || p[0].Status != coach.StatusNew {
		t.Errorf("with neither file: %+v", p)
	}
}

// TestCoachProjectR2FromProjectWindows fires R2 from three windows of the
// project's sessions alone, built in memory: the other project's falling
// rate and the saved global snapshot do not count, and nothing is saved.
func TestCoachProjectR2FromProjectWindows(t *testing.T) {
	h := newProjectHome(t)
	ends := []time.Time{
		time.Date(2025, 12, 27, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC),
	}
	other := filepath.Join(h.home, "work", "other")
	for w, end := range ends {
		for i := 0; i < 10; i++ {
			at := end.Add(-time.Duration(i+1) * time.Hour)
			mine := map[string]int{}
			if i < 2+w {
				mine["unverified_claim"] = 1
			}
			h.add(h.project, at, mine)
			theirs := map[string]int{}
			if i < 9-3*w {
				theirs["unverified_claim"] = 1
			}
			h.add(other, at, theirs)
		}
	}
	before := tree(t, filepath.Join(h.root, "weekly"))
	res := h.coach("--project", h.project)
	r2 := byRule(res, coach.RuleFriction)
	if len(r2) != 1 || r2[0].Title != "Verify before reporting done" || r2[0].Target != coach.TargetProjectClaudeMD {
		t.Fatalf("R2 %+v, notes %v", r2, res.Notes)
	}
	var rates []float64
	for _, w := range r2[0].Evidence.Weeks {
		rates = append(rates, w.Rate)
	}
	if fmt.Sprint(rates) != "[0.2 0.3 0.4]" {
		t.Errorf("rates %v", rates)
	}
	if after := tree(t, filepath.Join(h.root, "weekly")); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("snapshot directory changed")
	}
	if g := byRule(h.coach(), coach.RuleFriction); len(g) != 0 {
		t.Errorf("global run fires R2 from the falling combined rate: %+v", g)
	}
}

func TestCoachProjectRefusals(t *testing.T) {
	h := newProjectHome(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--project", "/"}, "--project / is the filesystem root"},
		{[]string{"--project", h.claude}, "is the Claude config directory: its CLAUDE.md is the global one"},
		{[]string{"--project", h.project, "--draft"}, "--draft does not take --project: model drafts target the global CLAUDE.md only"},
	} {
		before := tree(t, h.home)
		_, err := captureStdout(t, func() error { return cmdCoach(h.args(c.args...)) })
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err %v, want %q", c.args, err, c.want)
		}
		if after := tree(t, h.home); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Errorf("%v wrote files", c.args)
		}
	}
}

func TestCoachProjectNoSessions(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	empty := filepath.Join(h.home, "work", "empty")
	res := h.coach("--project", empty)
	want := "no substantive sessions under " + empty + " in this window"
	if len(res.Proposals) != 0 || len(res.Notes) != 1 || res.Notes[0] != want || res.Project != empty {
		t.Errorf("result %+v", res)
	}
}

// TestCoachProjectSavedApart saves the project's proposals owner-only under
// coach/projects/<key>/, where a global apply never looks, and a project
// proposal named by --proposals is refused with nothing written.
func TestCoachProjectSavedApart(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	global := h.coach()
	proj := h.coach("--project", h.project)
	reports := filepath.Join(h.home, "claude-weekly-insights")
	sum := sha256.Sum256([]byte(h.project))
	dir := filepath.Join(reports, "coach", "projects", hex.EncodeToString(sum[:])[:12])
	file := filepath.Join(dir, "proposals-7d-2026-01-10.json")
	for path, mode := range map[string]os.FileMode{filepath.Join(reports, "coach", "projects"): 0o700, dir: 0o700, file: 0o600} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != mode {
			t.Errorf("%s mode %v, want %v", path, fi.Mode().Perm(), mode)
		}
	}
	saved, path, err := coach.LoadProposals(reports, file)
	if err != nil || saved.Project != h.project || path != file || len(saved.Proposals) != len(proj.Proposals) {
		t.Fatalf("saved %+v, %s, %v", saved, path, err)
	}
	// Make the project file the newest of all; the global glob still skips it.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	if _, path, err := coach.LoadProposals(reports, ""); err != nil || filepath.Dir(path) != filepath.Join(reports, "coach") {
		t.Errorf("global load picked %s, %v", path, err)
	}
	g := byRule(global, coach.RuleHarness)[0]
	var out bytes.Buffer
	if err := cmdCoachApply(&out, "apply", []string{g.ID, "--claude-dir", h.claude}); err != nil {
		t.Fatalf("global apply dry run: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "dry run: nothing was written") {
		t.Errorf("apply output %s", out.String())
	}

	before := tree(t, h.home)
	p := byRule(proj, coach.RuleHarness)[0]
	out.Reset()
	err = cmdCoachApply(&out, "apply", []string{p.ID, "--proposals", file, "--claude-dir", h.claude, "--write"})
	if err == nil || err.Error() != p.ID+": project proposals are not applied by this version" {
		t.Errorf("err %v", err)
	}
	if strings.Contains(out.String(), "+++") || strings.Contains(out.String(), "written") {
		t.Errorf("a diff or write was printed: %s", out.String())
	}
	if after := tree(t, h.home); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("the home changed")
	}
}

// TestCoachProjectFailuresUnderProject checks the failures a project run
// reads: every one carries a project path under DIR.
func TestCoachProjectFailuresUnderProject(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	var cf commonFlags
	fset := flag.NewFlagSet("t", flag.ContinueOnError)
	cf.bind(fset)
	if err := fset.Parse([]string{"--root", h.root, "--days", "7", "--end", "2026-01-10", "--include-scratch"}); err != nil {
		t.Fatal(err)
	}
	p, o, err := cf.resolve()
	if err != nil {
		t.Fatal(err)
	}
	o.Project = h.project
	r, err := window.Select(p, o)
	if err != nil {
		t.Fatal(err)
	}
	fails := failures.Collect(p, r.Substantive)
	if len(fails) != 9 {
		t.Fatalf("%d failures, want the project session's 9", len(fails))
	}
	for _, f := range fails {
		if f.Project != h.project && !strings.HasPrefix(f.Project, h.project+string(filepath.Separator)) {
			t.Errorf("failure from %s", f.Project)
		}
	}
}
