package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// TestCoachApplyRevertCommand drives the subcommands against a temporary
// home and a temporary --claude-dir only.
func TestCoachApplyRevertCommand(t *testing.T) {
	home, claude := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, "claude-weekly-insights", "coach")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "db8270ec6d45" // the ID Validate requires for this R3 change
	res := coach.Result{Proposals: []coach.Proposal{{ID: id, Rule: coach.RuleHarness, Title: "Read before editing",
		Target: coach.TargetClaudeMD, Change: "- Read a file before editing or overwriting it.", Evidence: coach.Evidence{Count: 3}}}}
	b, _ := json.Marshal(res)
	if err := os.WriteFile(filepath.Join(dir, "proposals-7d-2026-11-29.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(claude, "CLAUDE.md")
	if err := os.WriteFile(md, []byte("# Mine\n\n- keep this\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(verb string, args ...string) (string, error) {
		var out bytes.Buffer
		err := cmdCoachApply(&out, verb, append(args, "--claude-dir", claude))
		return out.String(), err
	}
	out, err := run("apply", id)
	if err != nil || !strings.Contains(out, "+- Read a file before editing") || !strings.Contains(out, "dry run: nothing was written") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	t.Logf("dry run output:\n%s", out)
	if got, _ := os.ReadFile(md); string(got) != "# Mine\n\n- keep this\n" {
		t.Fatal("dry run wrote")
	}
	if _, err := run("apply", "nope"); err == nil || !strings.Contains(err.Error(), id) {
		t.Fatalf("unknown ID: %v", err)
	}
	if _, err := run("apply"); err == nil {
		t.Fatal("apply with no ID accepted")
	}
	if out, err = run("apply", id, "--write"); err != nil || !strings.Contains(out, "written, sha256") {
		t.Fatalf("write: %v\n%s", err, out)
	}
	recs, _ := coach.Records(filepath.Join(home, "claude-weekly-insights"))
	if len(recs) != 1 || recs[0].Label != "2026-11-29" {
		t.Fatalf("records %+v", recs)
	}
	if _, err := run("revert"); err == nil {
		t.Fatal("revert with no ID accepted")
	}
	if out, err = run("revert", id, "--write"); err != nil || !strings.Contains(out, "-- Read a file") {
		t.Fatalf("revert: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(md); string(got) != "# Mine\n\n- keep this\n" {
		t.Fatalf("revert left %q", got)
	}
}
