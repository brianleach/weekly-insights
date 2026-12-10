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
)

// learnFixture adds a history to coachFixture's home: the R5 kind stuck once
// and holding once (boosted), the R2 kind holding once and regressed once
// (demoted), the R1 proposal itself reverted twice (suppressed), and nothing
// for the R4 kinds (thin history). Kind outcomes sit on synthetic IDs, so no
// proposal gets a verdict of its own. It returns the home, the window
// arguments and the R1 proposal's ID.
func learnFixture(t *testing.T) (string, []string, string) {
	t.Helper()
	home, args := coachFixture(t)
	out, err := captureStdout(t, func() error { return cmdCoach(append(args, "--json", "--no-learn")) })
	if err != nil {
		t.Fatal(err)
	}
	var res coach.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	r1 := ""
	for _, p := range res.Proposals {
		if p.Rule == coach.RuleCorrection {
			r1 = p.ID
		}
	}
	if r1 == "" {
		t.Fatalf("no R1 proposal: %s", out)
	}
	md := filepath.Join(home, ".claude", "CLAUDE.md")
	at := func(d int) *time.Time {
		x := time.Date(2025, 12, 1, 9, 0, 0, 0, time.UTC).AddDate(0, 0, d)
		return &x
	}
	recs := []coach.Record{
		{Action: coach.ActionApplied, ID: "500000000001", Rule: coach.RuleShell, Target: md, AppliedAt: at(0)},
		{Action: coach.ActionApplied, ID: "500000000002", Rule: coach.RuleShell, Target: md, AppliedAt: at(1)},
		{Action: coach.ActionApplied, ID: "200000000001", Rule: coach.RuleFriction, Target: md, AppliedAt: at(0)},
		{Action: coach.ActionApplied, ID: "200000000002", Rule: coach.RuleFriction, Target: md, AppliedAt: at(1)},
		{Action: coach.ActionApplied, ID: r1, Rule: coach.RuleCorrection, Target: md, AppliedAt: at(2)},
		{Action: coach.ActionReverted, ID: r1, Rule: coach.RuleCorrection, Target: md, RevertedAt: at(3)},
		{Action: coach.ActionApplied, ID: r1, Rule: coach.RuleCorrection, Target: md, AppliedAt: at(9)},
		{Action: coach.ActionReverted, ID: r1, Rule: coach.RuleCorrection, Target: md, RevertedAt: at(10)},
	}
	var lines []string
	for _, r := range recs {
		b, _ := json.Marshal(r)
		lines = append(lines, string(b))
	}
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	writeFile(t, filepath.Join(coachDir, "applied.jsonl"), strings.Join(lines, "\n")+"\n")
	lines = nil
	for id, outcome := range map[string]string{
		"500000000001": coach.OutcomeStuck, "500000000002": coach.OutcomeHolding,
		"200000000001": coach.OutcomeHolding, "200000000002": coach.OutcomeRegressed,
	} {
		b, _ := json.Marshal(coach.Verdict{CheckedAt: *at(20), ID: id, Outcome: outcome, Reason: "synthetic"})
		lines = append(lines, string(b))
	}
	writeFile(t, filepath.Join(coachDir, "checks.jsonl"), strings.Join(lines, "\n")+"\n")
	return home, args, r1
}

// TestCmdCoachLearnedRanking runs coach over a learned history: --all lists
// the suppressed proposal, the default counts it, --no-learn prints the
// order from before learning, apply still finds the suppressed ID, and the
// Claude config directory is byte-identical afterwards.
func TestCmdCoachLearnedRanking(t *testing.T) {
	home, args, r1 := learnFixture(t)
	claude := filepath.Join(home, ".claude")
	plain, err := captureStdout(t, func() error { return cmdCoach(append(args, "--no-learn")) })
	if err != nil {
		t.Fatal(err)
	}
	before := tree(t, claude)
	all, err := captureStdout(t, func() error { return cmdCoach(append(args, "--all")) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("coach --all output:\n%s", all)
	for _, want := range []string{
		"learned:  boosted x1.5, base 3: kind R5:claude_md stuck 1, holding 1 of 2 decided",
		"learned:  demoted x0.5, base 4: kind R2:claude_md holding 1, regressed 1 of 2 decided",
		"learned:  thin_history x1, base 3: 0 decided fixes of this kind",
		"\nsuppressed:\n- [" + r1 + "] R1 Recurring correction",
		"removed or reverted 2 times, apply it by ID to override",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("--all output missing %q", want)
		}
	}
	// The boosted R5 now outranks the demoted R2 whose base was higher.
	if strings.Index(all, "R5 Check paths first") > strings.Index(all, "R2 Verify before reporting done") {
		t.Errorf("boosted proposal not above the demoted one")
	}
	def, err := captureStdout(t, func() error { return cmdCoach(args) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, "1 suppressed, see --all") || strings.Contains(def, "\nsuppressed:") {
		t.Errorf("default output:\n%s", def)
	}
	if after := tree(t, claude); !equalTrees(before, after) {
		t.Errorf("coach changed the Claude config directory")
	}
	again, err := captureStdout(t, func() error { return cmdCoach(append(args, "--no-learn")) })
	if err != nil {
		t.Fatal(err)
	}
	if again != plain || strings.Contains(again, "learned:") || strings.Contains(again, "suppressed") {
		t.Errorf("--no-learn differs from the ranking before learning:\n%s\n%s", plain, again)
	}
	// The last run saved a --no-learn file; save the learned one again so
	// apply reads a proposals file where the ID is suppressed.
	if _, err := captureStdout(t, func() error { return cmdCoach(args) }); err != nil {
		t.Fatal(err)
	}
	res, _, err := coach.LoadProposals(filepath.Join(home, "claude-weekly-insights"), "")
	if err != nil || len(res.Suppressed) != 1 || res.Suppressed[0].ID != r1 {
		t.Fatalf("saved proposals: %v %+v", err, res.Suppressed)
	}
	var out bytes.Buffer
	if err := cmdCoachApply(&out, "apply", []string{r1, "--claude-dir", claude}); err != nil {
		t.Fatalf("apply suppressed ID: %v", err)
	}
	if !strings.Contains(out.String(), "+- Recurring correction") || !strings.Contains(out.String(), "dry run: nothing was written") {
		t.Errorf("apply dry run:\n%s", out.String())
	}
	if after := tree(t, claude); !equalTrees(before, after) {
		t.Errorf("apply dry run changed the Claude config directory")
	}
}

func equalTrees(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestCmdCoachReportsHistoryError breaks applied.jsonl: the learned run
// reports it, and --no-learn, which reads no history, does not.
func TestCmdCoachReportsHistoryError(t *testing.T) {
	home, args := coachFixture(t)
	dir := filepath.Join(home, "claude-weekly-insights", "coach")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "applied.jsonl"), "{not json\n")
	if _, err := captureStdout(t, func() error { return cmdCoach(args) }); err == nil {
		t.Errorf("broken applied.jsonl accepted")
	}
	if _, err := captureStdout(t, func() error { return cmdCoach(append(args, "--no-learn")) }); err != nil {
		t.Errorf("--no-learn read the history: %v", err)
	}
}
