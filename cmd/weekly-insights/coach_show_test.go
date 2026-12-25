package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
)

func show(args ...string) (string, error) {
	var out bytes.Buffer
	err := cmdCoachShow(&out, args)
	return out.String(), err
}

// showTranscript replaces a session's transcript with three failed calls a
// minute apart from the given hour, each with a full command and a follow-up.
func (h *projectHome) showTranscript(session, hour int, cwd string) string {
	h.t.Helper()
	long := "ls missing " + strings.Repeat("/a/long/path ", 20) + "tail-end"
	var lines []string
	for i := 1; i <= 3; i++ {
		at := func(sec int) string { return fmt.Sprintf("2026-01-08T%02d:%02d:%02dZ", hour, i, sec) }
		lines = append(lines,
			fmt.Sprintf(`{"type":"assistant","timestamp":%q,"cwd":%q,"message":{"id":"m%d","content":[{"type":"tool_use","id":"t%d","name":"Bash","input":{"command":%q}}]}}`, at(0), cwd, i, i, long),
			fmt.Sprintf(`{"type":"user","timestamp":%q,"cwd":%q,"message":{"content":[{"type":"tool_result","tool_use_id":"t%d","is_error":true,"content":"ls: missing: No such file or directory"}]}}`, at(1), cwd, i),
			fmt.Sprintf(`{"type":"assistant","timestamp":%q,"cwd":%q,"message":{"id":"n%d","content":[{"type":"text","text":"Try %d:%d."},{"type":"tool_use","id":"u%d","name":"Bash","input":{"command":"ls -a"}}]}}`, at(2), cwd, i, hour, i, i))
	}
	id := fmt.Sprintf("%08x-1111-4111-8111-111111111111", session)
	writeFile(h.t, filepath.Join(h.claude, "projects", "-work", id+".jsonl"), strings.Join(lines, "\n")+"\n")
	return long
}

func TestCoachShow(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	h.add(h.project, time.Date(2026, 1, 9, 10, 0, 0, 0, time.UTC), nil)
	h.showTranscript(4, 12, h.project) // the lower ID failed later
	long := h.showTranscript(5, 10, h.project)
	id := byRule(h.coach(), coach.RuleShell)[0].ID
	before := lstree(t, h.home)
	out, err := captureStdout(t, func() error { return cmdCoach([]string{"show", id}) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[" + id + "] R5 Check paths first  (new)\n",
		"2026-01-08 10:01 UTC  session 00000005-1111-4111-8111-111111111111  in " + h.project + "\n   Claude ran Bash:\n      " + long + "\n" +
			"   it failed with:\n      ls: missing: No such file or directory\n   next, Claude said:\n      Try 10:1.\n   next, Claude ran Bash:\n      ls -a\n",
		"\n6 moments shown, 6 counted in the proposal\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "Try 10:3.") > strings.Index(out, "Try 12:1.") {
		t.Errorf("not oldest first:\n%s", out)
	}
	if lstree(t, h.home) != before {
		t.Error("coach show wrote something")
	}
}

func TestCoachShowProject(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	h.coach() // saves the global file the refusals below name
	id := h.projectFixID()
	out, err := show("--project", h.project, id)
	if err != nil || !strings.Contains(out, "session 00000001-1111") || strings.Contains(out, "session 00000004-1111") ||
		!strings.Contains(out, "target:   project_claude_md ("+filepath.Join(h.project, "CLAUDE.md")+")") ||
		!strings.Contains(out, "3 moments shown, 3 counted") || !strings.Contains(out, "Claude ran Edit:\n      /work/a.go\n") {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := show(id); err == nil || !strings.Contains(err.Error(), "unknown proposal ID") ||
		!strings.Contains(err.Error(), "a project's proposal needs --project DIR") {
		t.Errorf("without --project: %v", err)
	}
	global := filepath.Join(h.home, "claude-weekly-insights", "coach", "proposals-7d-2026-01-10.json")
	if _, err := show(id, "--project", h.project, "--proposals", global); err == nil || !strings.Contains(err.Error(), "holds proposals for no project") {
		t.Errorf("a global file with --project: %v", err)
	}
	if _, err := show(id, "--project", ""); err == nil || err.Error() != "--project needs a directory" {
		t.Errorf("an empty --project: %v", err)
	}
	if _, err := show(id, "--project", h.claude); err == nil || !strings.Contains(err.Error(), "Claude config directory") {
		t.Errorf("the config directory as --project: %v", err)
	}
}

// TestCoachShowFindsAWindowThatEndedMidDay runs the coach without --end, so
// its window started mid-day too. A session just inside that start is outside
// the window the file name's date would give.
func TestCoachShowFindsAWindowThatEndedMidDay(t *testing.T) {
	h := newProjectHome(t)
	now := time.Now().UTC()
	h.add(h.project, now.AddDate(0, 0, -7).Add(time.Minute), nil, missingPath)
	var res coach.Result
	out, err := captureStdout(t, func() error {
		return cmdCoach([]string{"--root", h.root, "--claude-dir", h.claude, "--include-scratch", "--json"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	out, err = show(byRule(res, coach.RuleShell)[0].ID)
	if err != nil || !strings.Contains(out, "3 moments shown, 3 counted") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestCoachShowSaysWhatIsMissing(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	h.add(h.project, time.Date(2026, 1, 9, 10, 0, 0, 0, time.UTC), nil, missingPath)
	id := byRule(h.coach(), coach.RuleShell)[0].ID
	dir := filepath.Join(h.claude, "projects", "-work")
	if err := os.Remove(filepath.Join(dir, "00000004-1111-4111-8111-111111111111.jsonl")); err != nil {
		t.Fatal(err)
	}
	out, err := show(id)
	if err != nil || !strings.Contains(out, "\n3 moments shown, 6 counted in the proposal\nno transcript left to read for 1 of 2 sessions: 00000004\n") {
		t.Errorf("one lost: %v\n%s", err, out)
	}
	if strings.Contains(out, "more than one transcript") {
		t.Errorf("a clash that is not there:\n%s", out)
	}
	writeFile(t, filepath.Join(dir, "00000005-other.jsonl"), "")
	if out, err = show(id); err != nil || !strings.Contains(out, "more than one transcript starts with 00000005") {
		t.Errorf("shared: %v\n%s", err, out)
	}
	// A directory in place of a transcript opens but cannot be read.
	bad := filepath.Join(dir, "00000004-1111-4111-8111-111111111111.jsonl")
	if err := os.Mkdir(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err = show(id); err != nil || !strings.Contains(out, "sessions: 00000004\n") {
		t.Errorf("unreadable: %v\n%s", err, out)
	}
}

// TestCoachShowRefusesAnEditedFile edits the saved proposals the way a stray
// tool or hand could.
func TestCoachShowRefusesAnEditedFile(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	id := byRule(h.coach(), coach.RuleShell)[0].ID
	path := filepath.Join(h.home, "claude-weekly-insights", "coach", "proposals-7d-2026-01-10.json")
	saved := readFile(t, path)
	for name, c := range map[string]struct{ old, new, want string }{
		"change": {"Check that a path exists", "Never check that a path exists", "does not match its rule, target and change"},
		// The error lists the IDs in the file. JSON spells the escape out.
		"other ID": {`"id": "`, "\"id\": \"\\" + "u001b[2J", "unknown proposal ID"},
		"session":  {`"00000004"`, `"*"`, `"*" is not a session ID`},
	} {
		if !strings.Contains(saved, c.old) {
			t.Fatalf("%s: nothing to edit", name)
		}
		writeFile(t, path, strings.ReplaceAll(saved, c.old, c.new))
		if out, err := show(id); err == nil || out != "" || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%s: %q\n%s", name, err, out)
		}
	}
}

func TestCoachShowNamesAnotherProjectSafely(t *testing.T) {
	h := newProjectHome(t)
	file := filepath.Join(h.home, "other.json")
	b, _ := json.Marshal(coach.Result{Project: "/work/\x1b[2J"})
	writeFile(t, file, string(b))
	if _, err := show("x", "--project", h.project, "--proposals", file); err == nil || !strings.Contains(err.Error(), `holds proposals for /work/\033[2J`) {
		t.Errorf("%q", err)
	}
}

func TestCoachShowReadsARepeatedSessionOnce(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	id := byRule(h.coach(), coach.RuleShell)[0].ID
	path := filepath.Join(h.home, "claude-weekly-insights", "coach", "proposals-7d-2026-01-10.json")
	saved := readFile(t, path)
	writeFile(t, path, strings.ReplaceAll(saved, `"00000004"`, `"00000004", "00000004"`))
	if out, err := show(id); err != nil || readFile(t, path) == saved || !strings.Contains(out, "\n3 moments shown, 3 counted") {
		t.Errorf("%v\n%s", err, out)
	}
	if err := os.RemoveAll(filepath.Join(h.claude, "projects")); err != nil {
		t.Fatal(err)
	}
	if out, err := show(id); err != nil || !strings.Contains(out, "for 1 of 1 session: 00000004\n") {
		t.Errorf("lost: %v\n%s", err, out)
	}
}

func TestCoachShowSuppressedAndUsage(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	res := h.coach()
	p := byRule(res, coach.RuleShell)[0]
	file := filepath.Join(h.home, "suppressed.json")
	b, _ := json.Marshal(coach.Result{Suppressed: []coach.Proposal{p}})
	writeFile(t, file, string(b))
	if out, err := show(p.ID, "--proposals", file); err != nil || !strings.Contains(out, "3 moments shown") {
		t.Errorf("a suppressed proposal: %v\n%s", err, out)
	}
	for _, args := range [][]string{nil, {p.ID, p.ID}} {
		if _, err := show(args...); err == nil || !strings.HasPrefix(err.Error(), "usage: ") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
