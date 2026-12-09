package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// historyFixture builds a synthetic home whose coach directory holds an
// applied.jsonl with an apply, a revert and a reapply, a fix applied by an
// older version that kept no title or change, a weekly verdict history and
// three proposals files. It returns the home.
func historyFixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	claude := filepath.Join(home, ".claude")
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	for _, d := range []string{claude, coachDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	md, settings := filepath.Join(claude, "CLAUDE.md"), filepath.Join(claude, "settings.json")
	writeFile(t, md, "# Mine\n")
	writeFile(t, settings, `{"permissions":{"allow":["Bash(git log:*)"]}}`)
	at := func(d string) *time.Time {
		x, _ := time.Parse("2006-01-02", d)
		x = x.Add(9 * time.Hour)
		return &x
	}
	rec := func(action, id, rule, target, label, day, title string) coach.Record {
		r := coach.Record{Action: action, ID: id, Rule: rule, Target: target, Label: label, Days: 7, Title: title}
		if title != "" {
			r.Change = "- synthetic change for " + id
		}
		if action == coach.ActionApplied {
			r.AppliedAt = at(day)
		} else {
			r.RevertedAt = at(day)
		}
		return r
	}
	recs := []coach.Record{
		rec(coach.ActionApplied, "111111111111", coach.RuleHarness, md, "2026-11-01", "2026-11-02", "Read before editing"),
		rec(coach.ActionApplied, "222222222222", coach.RuleCorrection, md, "2026-11-01", "2026-11-02", "Recurring correction"),
		rec(coach.ActionReverted, "222222222222", coach.RuleCorrection, md, "", "2026-11-04", ""),
		rec(coach.ActionApplied, "222222222222", coach.RuleCorrection, md, "2026-11-15", "2026-11-16", "Recurring correction"),
		rec(coach.ActionApplied, "333333333333", coach.RuleDenied, settings, "2026-11-08", "2026-11-09", "Allow a read-only command"),
		// Written before apply kept the title and change.
		rec(coach.ActionApplied, "444444444444", coach.RuleShell, md, "2026-11-15", "2026-11-16", ""),
	}
	var lines []string
	for _, r := range recs {
		b, _ := json.Marshal(r)
		lines = append(lines, string(b))
	}
	writeFile(t, filepath.Join(coachDir, "applied.jsonl"), strings.Join(lines, "\n")+"\n")
	lines = nil
	for _, v := range []struct{ id, outcome, day string }{
		{"111111111111", coach.OutcomeHolding, "2026-11-09"},
		{"111111111111", coach.OutcomeHolding, "2026-11-16"},
		{"111111111111", coach.OutcomeHolding, "2026-11-23"},
		{"111111111111", coach.OutcomeStuck, "2026-11-30"},
		{"222222222222", coach.OutcomeRegressed, "2026-11-23"},
		{"333333333333", coach.OutcomeNotYet, "2026-11-16"},
		{"333333333333", coach.OutcomeRemoved, "2026-11-23"},
	} {
		b, _ := json.Marshal(coach.Verdict{CheckedAt: *at(v.day), ID: v.id, Outcome: v.outcome, Reason: "synthetic"})
		lines = append(lines, string(b))
	}
	writeFile(t, filepath.Join(coachDir, "checks.jsonl"), strings.Join(lines, "\n")+"\n")
	for label, ps := range map[string][]coach.Proposal{
		"2026-11-01": {
			{ID: "111111111111", Rule: coach.RuleHarness, Status: coach.StatusNew},
			{ID: "222222222222", Rule: coach.RuleCorrection, Status: coach.StatusNew},
		},
		"2026-11-08": {
			{ID: "222222222222", Rule: coach.RuleCorrection, Status: coach.StatusNew},
			{ID: "333333333333", Rule: coach.RuleDenied, Status: coach.StatusNew},
			{ID: "111111111111", Rule: coach.RuleHarness, Status: coach.StatusAlreadyPresent},
		},
		"2026-11-15": {
			{ID: "222222222222", Rule: coach.RuleCorrection, Status: coach.StatusNew},
			{ID: "444444444444", Rule: coach.RuleShell, Title: "Check paths first", Status: coach.StatusNew,
				Change: "- Check that a path exists before reading or running it, and prefer absolute paths."},
		},
	} {
		b, _ := json.Marshal(coach.Result{Proposals: ps})
		writeFile(t, filepath.Join(coachDir, "proposals-7d-"+label+".json"), string(b))
	}
	return home
}

// fullTree hashes every file and lists every directory under dir.
func fullTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := tree(t, dir)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			out[rel+"/"] = "dir"
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCmdCoachHistoryText prints the history over the fixture: each
// episode counted once, the revert read from applied.jsonl, the missing title
// filled from the proposals file, and the home byte-identical afterwards.
func TestCmdCoachHistoryText(t *testing.T) {
	home := historyFixture(t)
	before := fullTree(t, home)
	var out bytes.Buffer
	if err := cmdCoachHistory(&out, nil); err != nil {
		t.Fatal(err)
	}
	t.Logf("coach history:\n%s", out.String())
	if after := fullTree(t, home); !reflect.DeepEqual(before, after) {
		t.Fatalf("coach history changed the home:\nbefore %v\nafter  %v", before, after)
	}
	want := []string{
		"KIND               FIXES  DECIDED  STUCK  HOLDING  REGRESSED  REMOVED  REVERTED  OTHER",
		"R1:claude_md       1      2        0      0        1          0        1         0",
		"R3:claude_md       1      1        1      0        0          0        0         0",
		"R4:settings_allow  1      1        0      0        0          1        0         0",
		"R5:claude_md       1      0        0      0        0          0        0         1",
		"222222222222  R1    Recurring correction       2         regressed     3               1",
		"111111111111  R3    Read before editing        1         stuck         1               0",
		"333333333333  R4    Allow a read-only command  1         removed       1               0",
		"444444444444  R5    Check paths first          1         unchecked     1               0",
	}
	for _, w := range want {
		if !strings.Contains(out.String(), w+"\n") {
			t.Fatalf("output lacks %q:\n%s", w, out.String())
		}
	}
}

func TestCmdCoachHistoryJSON(t *testing.T) {
	home := historyFixture(t)
	before := fullTree(t, home)
	var out bytes.Buffer
	if err := cmdCoachHistory(&out, []string{"--json"}); err != nil {
		t.Fatal(err)
	}
	if after := fullTree(t, home); !reflect.DeepEqual(before, after) {
		t.Fatal("coach history --json changed the home")
	}
	var h coach.History
	if err := json.Unmarshal(out.Bytes(), &h); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	f, ok := h.ByID("222222222222")
	if !ok || len(f.Episodes) != 2 || f.Episodes[0].Outcome != coach.OutcomeReverted || f.Episodes[1].Outcome != coach.OutcomeRegressed {
		t.Fatalf("222222222222: %+v", f)
	}
	if !reflect.DeepEqual(f.WeeksProposed, []string{"2026-11-01", "2026-11-08", "2026-11-15"}) || f.WeeksIgnored != 1 {
		t.Fatalf("weeks %v ignored %d", f.WeeksProposed, f.WeeksIgnored)
	}
	if s, _ := h.ByID("111111111111"); s.Outcomes[coach.OutcomeStuck] != 1 || s.Outcomes[coach.OutcomeHolding] != 0 {
		t.Fatalf("four weekly lines should be one stuck episode: %v", s.Outcomes)
	}
	if k, _ := h.ByKind("R5:claude_md"); k.Unchecked != 1 || k.Decided != 0 {
		t.Fatalf("R5 kind %+v", k)
	}
}

// TestCmdCoachHistoryNothingYet runs on a home with no coach directory and
// creates none.
func TestCmdCoachHistoryNothingYet(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer
	if err := cmdCoachHistory(&out, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != "no applied fixes yet\n" {
		t.Fatalf("output %q", out.String())
	}
	if ents, _ := os.ReadDir(home); len(ents) != 0 {
		t.Fatalf("coach history created %v", ents)
	}
	if err := cmdCoachHistory(&out, []string{"--bogus"}); err == nil {
		t.Fatal("an unknown flag should be an error")
	}
}

func TestCmdCoachHistoryBadFiles(t *testing.T) {
	for _, name := range []string{"applied.jsonl", "checks.jsonl", "proposals-7d-2026-11-01.json"} {
		t.Run(name, func(t *testing.T) {
			home := historyFixture(t)
			writeFile(t, filepath.Join(home, "claude-weekly-insights", "coach", name), "{broken\n")
			if err := cmdCoachHistory(&bytes.Buffer{}, nil); err == nil {
				t.Fatalf("a broken %s should be an error", name)
			}
		})
	}
}
