package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

// draftFixture is coachFixture with uncovered friction in the current
// window, and a fake claude that writes a sentinel when run, saves its
// stdin, and prints reply.
func draftFixture(t *testing.T, reply string) (home string, args []string, sentinel, stdin string) {
	t.Helper()
	home, args = coachFixture(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	path := filepath.Join(home, ".claude", "usage-data", "weekly", snapshot.FileName("2026-01-10", 7))
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s snapshot.Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	s.Sessions.WithFacets = 10
	s.Friction = map[string]int{"wrong_approach": 4, "unverified_claim": 9}
	s.FrictionDetails = []snapshot.FrictionDetail{{Session: "bbbbbbbb", Date: "2026-01-06", Project: "/work/app",
		Detail: "Took the wrong approach to /work/app/internal/db.go"}}
	if b, err = json.Marshal(s); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sentinel, stdin = filepath.Join(dir, "ran"), filepath.Join(dir, "stdin")
	replyFile := filepath.Join(dir, "reply")
	if err := os.WriteFile(replyFile, []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ntouch " + sentinel + "\ncat > " + stdin + "\ncat " + replyFile + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	// The fake is also the claude on PATH, so a default --claude would run it.
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home, append(args, "--claude", bin), sentinel, stdin
}

const draftReply = `Here are the drafts:
{"proposals":[
 {"gap":"friction:wrong_approach","title":"Confirm the approach first","change":"- Before a change that touches more than one file, state the approach in one line and wait for a yes."},
 {"gap":"failure:mcp_error:none","title":"Unknown","change":"- x"},
 {"gap":"friction:wrong_approach","title":"Second","change":"- y"}
]}`

func TestCoachWithoutDraftNeverRunsClaude(t *testing.T) {
	_, args, sentinel, _ := draftFixture(t, draftReply)
	out, err := captureStdout(t, func() error { return cmdCoach(args) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("coach without --draft ran the claude binary")
	}
	if strings.Contains(out, "model-drafted") || strings.Contains(out, "M1") {
		t.Errorf("drafted output without --draft:\n%s", out)
	}
}

func TestCoachDraftDryRunSendsNothing(t *testing.T) {
	home, args, sentinel, _ := draftFixture(t, draftReply)
	out, err := captureStdout(t, func() error { return cmdCoach(append(args, "--draft", "--dry-run")) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("coach --draft --dry-run:\n%s", out)
	for _, want := range []string{"gap friction:wrong_approach  4 events, 10 sessions of 12",
		"Example: Took the wrong approach to <path>\n", "nothing was sent", "--- stdin ("} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q", want)
		}
	}
	if strings.Contains(out, "unverified_claim") || strings.Contains(out, "bbbbbbbb") {
		t.Errorf("dry run input carries an excluded label or a session id")
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("dry run ran the claude binary")
	}
	if m, _ := filepath.Glob(filepath.Join(home, "claude-weekly-insights", "coach", "*")); len(m) != 0 {
		t.Errorf("dry run saved %v", m)
	}
	if err := cmdCoach(append(args, "--dry-run")); err == nil {
		t.Error("--dry-run without --draft accepted")
	}
}

func TestCoachDraftLabelsKeepsAndRejects(t *testing.T) {
	home, args, sentinel, stdin := draftFixture(t, draftReply)
	out, err := captureStdout(t, func() error { return cmdCoach(append(args, "--draft")) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("coach --draft:\n%s", out)
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatal("--draft did not run the claude binary")
	}
	sent, _ := os.ReadFile(stdin)
	if !strings.HasPrefix(string(sent), "Gap: friction:wrong_approach\n") || strings.Contains(string(sent), "/work/app") {
		t.Errorf("stdin %q", sent)
	}
	for _, want := range []string{"M1 [model-drafted] Confirm the approach first", "risk medium: model-drafted, review the wording",
		`note: draft for unknown gap "failure:mcp_error:none" dropped`, "note: second draft for gap friction:wrong_approach dropped"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	res, _, err := coach.LoadProposals(filepath.Join(home, "claude-weekly-insights"), "")
	if err != nil {
		t.Fatal(err)
	}
	var m1 *coach.Proposal
	for i, p := range res.Proposals {
		if p.Rule == coach.RuleDrafted {
			m1 = &res.Proposals[i]
		}
	}
	if m1 == nil || m1.Source != coach.SourceModel || m1.Metric == nil || m1.Metric.GapKey() != "friction:wrong_approach" {
		t.Fatalf("saved proposals lack the drafted one: %+v", res.Proposals)
	}
	raw := filepath.Join(coachDir, "drafts-7d-2026-01-10.txt")
	if fi, err := os.Stat(raw); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("raw reply: %v", err)
	}
	// The drafted fix applies through the ordinary path.
	var buf bytes.Buffer
	if err := cmdCoachApply(&buf, "apply", []string{m1.ID, "--claude-dir", filepath.Join(home, ".claude")}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), " model-drafted -->") {
		t.Errorf("apply dry run:\n%s", buf.String())
	}
}

func TestCoachDraftFailureKeepsRuleProposals(t *testing.T) {
	_, args, _, _ := draftFixture(t, "Not logged in. Please run /login")
	out, err := captureStdout(t, func() error { return cmdCoach(append(args, "--draft")) })
	if err != nil {
		t.Fatalf("a failed draft failed coach: %v", err)
	}
	if !strings.Contains(out, "note: draft failed, rule proposals only:") || !strings.Contains(out, "R1 Recurring correction") {
		t.Errorf("output:\n%s", out)
	}
}

func TestWeekCoachDraftFlag(t *testing.T) {
	args, out, log := weekFixture(t)
	if _, err := captureStdout(t, func() error { return cmdWeek(append(args, "--coach-draft")) }); err != nil {
		t.Fatalf("week: %v", err)
	}
	m := readBundle(t, filepath.Join(out, "week-7d-2026-01-10"))
	var reason string
	for _, s := range m.Steps {
		if s.Name == "coach-draft" {
			reason = s.Reason + " " + s.Status
		}
	}
	// One session is too few to draft for, so nothing is sent.
	if !strings.Contains(reason, "draft stood down") || !strings.HasSuffix(reason, " ok") {
		t.Errorf("coach-draft step %q", reason)
	}
	if b, _ := os.ReadFile(log); strings.Contains(string(b), "Gap:") {
		t.Error("week sent gap data while drafting stood down")
	}
}
