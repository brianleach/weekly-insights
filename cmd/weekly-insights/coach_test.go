package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

// coachFixture builds a synthetic home: three saved 7-day snapshots with a
// rising unverified-claim rate and a correction repeated in two sessions, and
// one session whose transcript fails the same ways three times each.
func coachFixture(t *testing.T) (home string, args []string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	claude := filepath.Join(home, ".claude")
	root := filepath.Join(claude, "usage-data")
	projects := filepath.Join(claude, "projects", "-work-app")
	for _, d := range []string{filepath.Join(root, "session-meta"), filepath.Join(root, "weekly"), projects} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for i, label := range []string{"2025-12-27", "2026-01-03", "2026-01-10"} {
		s := snapshot.Snapshot{
			Window:   snapshot.Window{Label: label, Days: 7},
			Sessions: snapshot.Sessions{Substantive: 12, FacetSource: map[string]int{"canonical": 12}},
			Rates:    map[string]float64{snapshot.RateUnverifiedClaim: 0.2 + 0.1*float64(i)},
		}
		if label == "2026-01-10" {
			s.UserCorrections = []snapshot.UserCorrection{
				{Session: "bbbbbbbb", Date: "2026-01-06", Quote: "Use the Makefile targets, not raw go commands."},
				{Session: "cccccccc", Date: "2026-01-09", Quote: "use the makefile targets not raw go commands"},
			}
		}
		b, _ := json.Marshal(s)
		if err := os.WriteFile(filepath.Join(root, "weekly", snapshot.FileName(label, 7)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	id := "aaaaaaaa-1111-4111-8111-111111111111"
	var lines []string
	n := 0
	fail := func(tool, input, text string) {
		n++
		use := fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t%d","name":%q,"input":%s}]}}`, n, tool, input)
		res := fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t%d","is_error":true,"content":%q}]}}`, n, text)
		lines = append(lines, use, res)
	}
	denied := "Permission for this action has been denied by the auto mode classifier. Reason: [Scope]"
	for i := 0; i < 3; i++ {
		fail("Bash", `{"command":"git status"}`, denied)
		fail("Bash", `{"command":"rm -rf build"}`, denied)
		fail("Edit", `{"file_path":"/work/app/a.go"}`, "<tool_use_error>File has not been read yet. Read it first.</tool_use_error>")
		fail("Bash", `{"command":"ls missing"}`, "ls: missing: No such file or directory")
	}
	meta := `{"session_id":"` + id + `","project_path":"/work/app","start_time":"2026-01-08T10:00:00Z","duration_minutes":30,"user_message_count":10}`
	for p, b := range map[string]string{
		filepath.Join(root, "session-meta", id+".json"): meta,
		filepath.Join(projects, id+".jsonl"):            strings.Join(lines, "\n") + "\n",
		filepath.Join(claude, "CLAUDE.md"):              "# Mine\n\n- Read a file before editing or overwriting it.\n",
		filepath.Join(claude, "settings.json"):          `{"permissions":{"allow":["Bash(make:*)"]}}`,
	} {
		if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, []string{"--root", root, "--days", "7", "--end", "2026-01-10"}
}

// tree hashes every file under dir by relative path.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out[rel] = fmt.Sprintf("%x", sha256.Sum256(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCmdCoachWritesOnlyItsProposalsFile runs coach over the fixture and
// asserts the Claude config directory is byte-identical afterwards and the
// only new file anywhere under the home is the proposals file.
func TestCmdCoachWritesOnlyItsProposalsFile(t *testing.T) {
	home, args := coachFixture(t)
	before := tree(t, home)
	out, err := captureStdout(t, func() error {
		return cmdCoach(append(args, "--claude-dir", filepath.Join(home, ".claude")))
	})
	if err != nil {
		t.Fatalf("coach: %v", err)
	}
	t.Logf("coach output:\n%s", out)
	after := tree(t, home)
	proposals := filepath.Join("claude-weekly-insights", "coach", "proposals-7d-2026-01-10.json")
	for rel, h := range before {
		if after[rel] != h {
			t.Errorf("%s changed", rel)
		}
	}
	for rel := range after {
		if _, ok := before[rel]; !ok && rel != proposals {
			t.Errorf("unexpected new file %s", rel)
		}
	}
	fi, err := os.Stat(filepath.Join(home, proposals))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("proposals file: %v %v", fi, err)
	}
	if di, _ := os.Stat(filepath.Dir(filepath.Join(home, proposals))); di.Mode().Perm() != 0o700 {
		t.Errorf("coach dir mode %v", di.Mode().Perm())
	}
	for _, want := range []string{"R1 Recurring correction", "R2 Verify before reporting done",
		"Bash(git status:*)", "uses rm, no allow rule", "R5 Check paths first", "already_present"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q", want)
		}
	}
	if strings.Contains(out, "Bash(rm") {
		t.Errorf("proposed an allow rule for rm")
	}
}

func TestCmdCoachJSONAndConfigDirEnv(t *testing.T) {
	home, args := coachFixture(t)
	// No saved snapshot for this window: the coach builds one in memory and
	// saves nothing. The config dir comes from CLAUDE_CONFIG_DIR.
	if err := os.Remove(filepath.Join(home, ".claude", "usage-data", "weekly", "2026-01-10.json")); err != nil {
		t.Fatal(err)
	}
	alt := t.TempDir()
	if err := os.WriteFile(filepath.Join(alt, "settings.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", alt)
	out, err := captureStdout(t, func() error { return cmdCoach(append(args, "--json")) })
	if err != nil {
		t.Fatalf("coach: %v", err)
	}
	var res coach.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if !strings.Contains(strings.Join(res.Notes, " "), "settings.json is not valid JSON") {
		t.Errorf("notes %v", res.Notes)
	}
	for _, p := range res.Proposals {
		if p.Status != coach.StatusNew {
			t.Errorf("%s is %s with an empty CLAUDE.md", p.Rule, p.Status)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "usage-data", "weekly", "2026-01-10.json")); err == nil {
		t.Errorf("coach saved a snapshot")
	}
	if got := resolveClaudeDir("", "/h"); got != alt {
		t.Errorf("resolveClaudeDir = %q", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got := resolveClaudeDir("", "/h"); got != filepath.Join("/h", ".claude") {
		t.Errorf("resolveClaudeDir default = %q", got)
	}
}

// TestCmdCoachReturnsCoachRunError makes CLAUDE.md a directory so reading it
// fails with something other than "not exist", and asserts cmdCoach reports
// that error instead of carrying on and writing proposals.
func TestCmdCoachReturnsCoachRunError(t *testing.T) {
	home, args := coachFixture(t)
	alt := t.TempDir()
	if err := os.MkdirAll(filepath.Join(alt, "CLAUDE.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := cmdCoach(append(args, "--claude-dir", alt))
	if err == nil {
		t.Fatal("expected an error reading CLAUDE.md")
	}
	if !strings.Contains(err.Error(), filepath.Join(alt, "CLAUDE.md")) {
		t.Errorf("error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(home, "claude-weekly-insights")); statErr == nil {
		t.Errorf("wrote proposals despite the read error")
	}
}

// TestCmdCoachReturnsWriteProposalsError blocks the reports directory with a
// regular file, so creating <home>/claude-weekly-insights/coach fails.
func TestCmdCoachReturnsWriteProposalsError(t *testing.T) {
	home, args := coachFixture(t)
	if err := os.WriteFile(filepath.Join(home, "claude-weekly-insights"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return cmdCoach(append(args, "--claude-dir", filepath.Join(home, ".claude")))
	})
	if err == nil {
		t.Fatalf("expected an error creating the coach directory, printed:\n%s", out)
	}
	if !strings.Contains(err.Error(), filepath.Join(home, "claude-weekly-insights", "coach")) {
		t.Errorf("error = %v", err)
	}
}

// TestCmdCoachReturnsResolveError gives --end a value that is not a date, so
// the common flags fail to resolve and nothing is read or written.
func TestCmdCoachReturnsResolveError(t *testing.T) {
	home, args := coachFixture(t)
	err := cmdCoach(append(args, "--end", "20260110"))
	if err == nil {
		t.Fatal("expected an error for a malformed --end")
	}
	if !strings.Contains(err.Error(), "20260110") {
		t.Errorf("error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(home, "claude-weekly-insights")); statErr == nil {
		t.Errorf("wrote proposals despite the flag error")
	}
}

// TestCmdCoachReturnsHomeDirError clears HOME so the home directory lookup
// fails, since every path the coach reads and writes hangs off it.
func TestCmdCoachReturnsHomeDirError(t *testing.T) {
	home, args := coachFixture(t)
	t.Setenv("HOME", "")
	err := cmdCoach(args)
	if err == nil {
		t.Fatal("expected an error with no home directory")
	}
	if !strings.Contains(err.Error(), "$HOME") {
		t.Errorf("error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(home, "claude-weekly-insights")); statErr == nil {
		t.Errorf("wrote proposals despite the home directory error")
	}
}

// TestCmdCoachDispatchesApplyAndRevert asserts the first positional argument
// routes to the apply/revert subcommand rather than the proposal report: both
// report their own usage when no id is given.
func TestCmdCoachDispatchesApplyAndRevert(t *testing.T) {
	coachFixture(t)
	err := cmdCoach([]string{"revert"})
	if err == nil || !strings.Contains(err.Error(), "coach revert <id>") {
		t.Fatalf("revert without an id: %v", err)
	}
	err = cmdCoach([]string{"apply"})
	if err == nil || !strings.Contains(err.Error(), "coach apply <id>...") {
		t.Fatalf("apply without an id: %v", err)
	}
}

// TestCmdCoachDispatchesCheck asserts `coach check` runs the check
// subcommand: it neither prints the ranked proposals nor writes a proposals
// file.
func TestCmdCoachDispatchesCheck(t *testing.T) {
	home, _ := coachFixture(t)
	out, err := captureStdout(t, func() error { return cmdCoach([]string{"check"}) })
	t.Logf("check returned %v, printed:\n%s", err, out)
	if strings.Contains(out, "R1 Recurring correction") || strings.Contains(out, "coach  2026") {
		t.Errorf("check printed the proposal report:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(home, "claude-weekly-insights", "coach")); statErr == nil {
		t.Errorf("check wrote a proposals file")
	}
}

// TestCmdCoachReturnsProposalsWriteError puts a directory where the proposals
// file belongs, so the reports directory and the verdict scan both succeed and
// only the final write fails. cmdCoach must return that error before printing
// any report.
func TestCmdCoachReturnsProposalsWriteError(t *testing.T) {
	home, args := coachFixture(t)
	blocked := filepath.Join(home, "claude-weekly-insights", "coach", "proposals-7d-2026-01-10.json")
	if err := os.MkdirAll(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return cmdCoach(append(args, "--claude-dir", filepath.Join(home, ".claude")))
	})
	if err == nil {
		t.Fatalf("expected an error writing %s, printed:\n%s", blocked, out)
	}
	if out != "" {
		t.Errorf("printed the report despite the write error:\n%s", out)
	}
	if fi, serr := os.Stat(blocked); serr != nil || !fi.IsDir() {
		t.Errorf("blocked path is no longer a directory: %v %v", fi, serr)
	}
}

// TestCmdCoachApplyReturnsParseError gives `coach apply` an undefined flag so
// the flag set's ContinueOnError parse fails, and asserts the error is handed
// back before anything is printed.
func TestCmdCoachApplyReturnsParseError(t *testing.T) {
	var buf strings.Builder
	err := cmdCoachApply(&buf, "apply", []string{"--bogus", "R1"})
	if err == nil {
		t.Fatal("expected a parse error for --bogus")
	}
	if !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Errorf("error = %v", err)
	}
	if buf.String() != "" {
		t.Errorf("wrote output after the parse error: %q", buf.String())
	}
}

// TestCmdCoachApplyReturnsHomeDirError clears HOME so os.UserHomeDir fails,
// and asserts `coach apply <id>` reports that error before touching any
// Claude config or proposals file.
func TestCmdCoachApplyReturnsHomeDirError(t *testing.T) {
	t.Setenv("HOME", "")
	var buf strings.Builder
	err := cmdCoachApply(&buf, "apply", []string{"R1"})
	if err == nil {
		t.Fatal("expected an error resolving the home directory")
	}
	if !strings.Contains(err.Error(), "$HOME") {
		t.Errorf("error = %v, want it to name $HOME", err)
	}
	if buf.String() != "" {
		t.Errorf("wrote output before failing: %q", buf.String())
	}
}

// TestCmdCoachApplyReportsProposalsLoadError asks apply to use a proposals
// file that does not exist, so LoadProposals fails before any outcome is
// printed.
func TestCmdCoachApplyReportsProposalsLoadError(t *testing.T) {
	home, _ := coachFixture(t)
	missing := filepath.Join(home, "claude-weekly-insights", "coach", "proposals-7d-1999-01-01.json")
	var buf strings.Builder
	err := cmdCoachApply(&buf, "apply", []string{"R1", "--proposals", missing})
	if err == nil {
		t.Fatalf("expected an error loading %s, printed:\n%s", missing, buf.String())
	}
	if !strings.Contains(err.Error(), filepath.Base(missing)) {
		t.Errorf("error = %v", err)
	}
	if buf.String() != "" {
		t.Errorf("printed outcomes despite the load error:\n%s", buf.String())
	}
}

// TestCmdCoachReturnsHomeDirError_NoHomeWithConfigDir keeps XDG_CONFIG_HOME
// pointing at a real directory so the common flags resolve, then clears HOME
// so os.UserHomeDir fails and cmdCoach stops before reading any Claude config
// or writing proposals.
func TestCmdCoachReturnsHomeDirErrorWithConfigDirSet(t *testing.T) {
	home, args := coachFixture(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("HOME", "")
	if err := os.Unsetenv("HOME"); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error { return cmdCoach(args) })
	if err == nil {
		t.Fatalf("expected an error with HOME unset, printed:\n%s", out)
	}
	if !strings.Contains(err.Error(), "$HOME") {
		t.Errorf("error = %v, want it to name $HOME", err)
	}
	if out != "" {
		t.Errorf("printed a report despite the home directory error:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(home, "claude-weekly-insights")); statErr == nil {
		t.Errorf("wrote proposals despite the home directory error")
	}
}

// TestCmdCoachReturnsWindowSelectError points --root at a directory whose
// name holds an unterminated character class, so listing the window's
// sessions fails and cmdCoach returns that error rather than printing or
// saving proposals.
func TestCmdCoachReturnsWindowSelectError(t *testing.T) {
	home, _ := coachFixture(t)
	bad := filepath.Join(home, "usage[data")
	if err := os.MkdirAll(filepath.Join(bad, "session-meta"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bad, "weekly"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return cmdCoach([]string{"--root", bad, "--days", "7", "--end", "2026-01-10",
			"--claude-dir", filepath.Join(home, ".claude")})
	})
	if err == nil {
		t.Fatalf("expected an error selecting the window, printed:\n%s", out)
	}
	if out != "" {
		t.Errorf("printed a report despite the window error:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(home, "claude-weekly-insights")); statErr == nil {
		t.Errorf("wrote proposals despite the window error")
	}
}

// TestCmdCoachDispatchesHistory applies a real proposal with --write, then
// asserts the first positional argument "history" routes to the history
// subcommand: it lists the applied change's id rather than printing the ranked
// proposals or saving another proposals file.
func TestCmdCoachDispatchesHistory(t *testing.T) {
	home, args := coachFixture(t)
	out, err := captureStdout(t, func() error {
		return cmdCoach(append(args, "--json", "--claude-dir", filepath.Join(home, ".claude")))
	})
	if err != nil {
		t.Fatalf("coach: %v", err)
	}
	var res coach.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	var id string
	for _, p := range res.Proposals {
		if p.Status == coach.StatusNew {
			id = p.ID
			break
		}
	}
	if id == "" {
		t.Fatalf("no new proposal to apply:\n%s", out)
	}
	var buf strings.Builder
	if err := cmdCoachApply(&buf, "apply", []string{id, "--write"}); err != nil {
		t.Fatalf("coach apply %s --write: %v, printed:\n%s", id, err, buf.String())
	}
	hist, err := captureStdout(t, func() error { return cmdCoach([]string{"history"}) })
	if err != nil {
		t.Fatalf("coach history: %v, printed:\n%s", err, hist)
	}
	if !strings.Contains(hist, id) {
		t.Errorf("history did not list the applied change %s:\n%s", id, hist)
	}
	if strings.Contains(hist, "R2 Verify before reporting done") {
		t.Errorf("history printed the proposal report:\n%s", hist)
	}
	files, err := filepath.Glob(filepath.Join(home, "claude-weekly-insights", "coach", "proposals-*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Errorf("proposals files after history = %v, want only the one coach wrote", files)
	}
}

// TestCmdCoachReturnsProposalsMkdirError points the reports directory at a
// dangling symlink: every read the coach does sees a missing path and
// succeeds, so only the final MkdirAll for <reports>/coach fails and cmdCoach
// must hand that error back instead of printing a report.
func TestCmdCoachReturnsProposalsMkdirError(t *testing.T) {
	home, args := coachFixture(t)
	reports := filepath.Join(home, "claude-weekly-insights")
	if err := os.Symlink(filepath.Join(home, "missing"), reports); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return cmdCoach(append(args, "--claude-dir", filepath.Join(home, ".claude")))
	})
	if err == nil {
		t.Fatalf("expected an error creating %s, printed:\n%s", filepath.Join(reports, "coach"), out)
	}
	if !strings.Contains(err.Error(), filepath.Join(reports, "coach")) {
		t.Errorf("error = %v, want it to name the coach directory", err)
	}
	if out != "" {
		t.Errorf("printed a report despite the write error:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(home, "missing")); statErr == nil {
		t.Errorf("created the symlink target instead of failing")
	}
}

// TestCoachProjectReturnsWindowSelectError points --project at a directory
// but --root at one whose name holds an unterminated character class, so
// selecting the project's window fails and coach --project returns that
// error instead of printing or saving project proposals.
func TestCoachProjectReturnsWindowSelectError(t *testing.T) {
	home, _ := coachFixture(t)
	bad := filepath.Join(home, "usage[data")
	for _, d := range []string{filepath.Join(bad, "session-meta"), filepath.Join(bad, "weekly")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	out, err := captureStdout(t, func() error {
		return cmdCoach([]string{"--root", bad, "--days", "7", "--end", "2026-01-10",
			"--claude-dir", filepath.Join(home, ".claude"), "--project", "/work/app"})
	})
	if err == nil {
		t.Fatalf("expected an error selecting the project window, printed:\n%s", out)
	}
	if out != "" {
		t.Errorf("printed a report despite the window error:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(home, "claude-weekly-insights")); statErr == nil {
		t.Errorf("wrote project proposals despite the window error")
	}
}

// TestCoachProjectReturnsRunError asks for the fixture project /work/app, so
// the project window has the fixture's substantive session, and makes the
// global CLAUDE.md a directory so reading it fails with something other than
// "not exist". coach --project must hand that error back.
func TestCoachProjectReturnsRunError(t *testing.T) {
	home, args := coachFixture(t)
	alt := t.TempDir()
	if err := os.MkdirAll(filepath.Join(alt, "CLAUDE.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return cmdCoach(append(args, "--claude-dir", alt, "--project", "/work/app"))
	})
	if err == nil {
		t.Fatalf("expected an error reading %s, printed:\n%s", filepath.Join(alt, "CLAUDE.md"), out)
	}
	if !strings.Contains(err.Error(), filepath.Join(alt, "CLAUDE.md")) {
		t.Errorf("error = %v, want it to name the global CLAUDE.md", err)
	}
	if out != "" {
		t.Errorf("printed a report despite the read error:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(home, "claude-weekly-insights")); statErr == nil {
		t.Errorf("wrote project proposals despite the read error")
	}
}

// TestCoachProjectReturnsWriteError points the reports directory at a
// dangling symlink: every read the project run does sees a missing path and
// succeeds, so only the final MkdirAll for <reports>/coach/projects/<key>
// fails and coach --project must return that error rather than print.
func TestCoachProjectReturnsWriteError(t *testing.T) {
	home, args := coachFixture(t)
	reports := filepath.Join(home, "claude-weekly-insights")
	if err := os.Symlink(filepath.Join(home, "missing"), reports); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return cmdCoach(append(args, "--claude-dir", filepath.Join(home, ".claude"), "--project", "/work/app"))
	})
	if err == nil {
		t.Fatalf("expected an error writing the project proposals, printed:\n%s", out)
	}
	if !strings.Contains(err.Error(), filepath.Join(reports, "coach", "projects")) {
		t.Errorf("error = %v, want it to name the projects directory", err)
	}
	if out != "" {
		t.Errorf("printed the project report despite the write error:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(home, "missing")); statErr == nil {
		t.Errorf("created the symlink target instead of failing")
	}
}
