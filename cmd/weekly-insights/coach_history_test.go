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

// TestCmdCoachHistoryBadFlagAfterID gives an unknown flag after the ID, so the
// re-parse of the arguments past it fails and the command returns that error.
func TestCmdCoachHistoryBadFlagAfterID(t *testing.T) {
	home := historyFixture(t)
	before := fullTree(t, home)
	var out bytes.Buffer
	err := cmdCoachHistory(&out, []string{"111111111111", "--bogus"})
	if err == nil {
		t.Fatal("an unknown flag after the ID should be an error")
	}
	if !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("error should name the bad flag: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("a failed parse should print nothing: %q", out.String())
	}
	if after := fullTree(t, home); !reflect.DeepEqual(before, after) {
		t.Fatal("a failed parse changed the home")
	}
}

// TestCmdCoachHistoryNoHome fails before reading anything when the home
// directory cannot be found, and prints nothing.
func TestCmdCoachHistoryNoHome(t *testing.T) {
	t.Setenv("HOME", "")
	var out bytes.Buffer
	err := cmdCoachHistory(&out, nil)
	if err == nil {
		t.Fatal("an undefined home should be an error")
	}
	if !strings.Contains(err.Error(), "HOME") {
		t.Fatalf("error %q should name HOME", err)
	}
	if out.Len() != 0 {
		t.Fatalf("output %q", out.String())
	}
}

// TestCmdCoachHistoryOwnLinesUnreadable makes the sources of the person's own
// tracked lines unreadable while the applied history still loads: the command
// fails at the own lines and prints nothing.
func TestCmdCoachHistoryOwnLinesUnreadable(t *testing.T) {
	home := historyFixture(t)
	md := filepath.Join(home, ".claude", "CLAUDE.md")
	if err := os.Remove(md); err != nil {
		t.Fatal(err)
	}
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	// A directory where a file belongs cannot be read whatever its format,
	// and the applied history comes from other files and still loads.
	for _, p := range []string{
		md,
		filepath.Join(coachDir, "own.jsonl"),
		filepath.Join(coachDir, "own-lines.jsonl"),
		filepath.Join(coachDir, "tracked.jsonl"),
		filepath.Join(coachDir, "yours.jsonl"),
	} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := cmdCoachHistory(&out, nil); err == nil {
		t.Fatalf("unreadable own lines should be an error; output:\n%s", out.String())
	}
	if out.Len() != 0 {
		t.Fatalf("nothing should be printed when the own lines cannot be read: %q", out.String())
	}
}

// TestCmdCoachHistoryJSONUnmarshalableTime gives the one record and the one
// verdict a time that RFC3339 can hold as written but that is outside the
// range JSON can print once it is normalised, so that marshalling the history
// fails: the command then writes nothing and says why.
func TestCmdCoachHistoryJSONUnmarshalableTime(t *testing.T) {
	home := historyFixture(t)
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	far := time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("far", -(23*60+59)*60))
	rec := coach.Record{
		Action: coach.ActionApplied, ID: "111111111111", Rule: coach.RuleHarness,
		Target: filepath.Join(home, ".claude", "CLAUDE.md"), Label: "2026-11-01", Days: 7,
		Title: "Read before editing", Change: "- synthetic change", AppliedAt: &far,
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(coachDir, "applied.jsonl"), string(b)+"\n")
	b, err = json.Marshal(coach.Verdict{CheckedAt: far, ID: "111111111111", Outcome: coach.OutcomeHolding, Reason: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(coachDir, "checks.jsonl"), string(b)+"\n")
	var out bytes.Buffer
	err = cmdCoachHistory(&out, []string{"--json"})
	if err == nil {
		t.Fatalf("a time JSON cannot hold should be an error; output:\n%s", out.String())
	}
	if !strings.Contains(err.Error(), "year") {
		t.Fatalf("error should name the year out of range, got %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("nothing should have been written, got %q", out.String())
	}
}

// TestCmdCoachHistoryFixStoryBadFiles asks for one fix's story over a broken
// applied.jsonl: the parse error comes back, and not the unknown-ID message.
func TestCmdCoachHistoryFixStoryBadFiles(t *testing.T) {
	home := historyFixture(t)
	writeFile(t, filepath.Join(home, "claude-weekly-insights", "coach", "applied.jsonl"), "{broken\n")
	var out bytes.Buffer
	err := cmdCoachHistory(&out, []string{"111111111111"})
	if err == nil {
		t.Fatal("a broken applied.jsonl should be an error")
	}
	if strings.Contains(err.Error(), "no applied fix has the ID") {
		t.Fatalf("the unreadable file should be reported, not a missing ID: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("nothing should be printed: %q", out.String())
	}
}

// TestCmdCoachHistoryFixStory prints one fix's story over the fixture, as
// JSON and as text: every check it had, oldest first, ending stuck.
func TestCmdCoachHistoryFixStory(t *testing.T) {
	historyFixture(t)
	var out bytes.Buffer
	if err := cmdCoachHistory(&out, []string{"111111111111", "--json"}); err != nil {
		t.Fatal(err)
	}
	var s coach.Story
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if s.ID != "111111111111" {
		t.Fatalf("story is for %q: %+v", s.ID, s)
	}
	checks := 0
	for _, e := range s.Events {
		if e.Kind == coach.EventChecked {
			checks++
		}
	}
	if checks != 4 {
		t.Fatalf("four weekly checks, got %d: %+v", checks, s.Events)
	}
	last := s.Events[len(s.Events)-1]
	if last.Kind != coach.EventChecked || last.Verdict.Outcome != coach.OutcomeStuck {
		t.Fatalf("last event %+v", last)
	}
	out.Reset()
	if err := cmdCoachHistory(&out, []string{"111111111111"}); err != nil {
		t.Fatal(err)
	}
	t.Logf("coach history 111111111111:\n%s", out.String())
	for _, w := range []string{"111111111111", "Read before editing", coach.OutcomeStuck} {
		if !strings.Contains(out.String(), w) {
			t.Fatalf("story text lacks %q:\n%s", w, out.String())
		}
	}
}

// TestCmdCoachHistoryUnknownFix names the IDs that start with one no record
// has, and writes nothing.
func TestCmdCoachHistoryUnknownFix(t *testing.T) {
	historyFixture(t)
	var out bytes.Buffer
	err := cmdCoachHistory(&out, []string{"1111"})
	if err == nil {
		t.Fatalf("an ID no record has should be an error, output %q", out.String())
	}
	want := "no applied fix has the ID 1111; IDs that start the same: 111111111111"
	if err.Error() != want {
		t.Fatalf("error %q, want %q", err.Error(), want)
	}
	if out.Len() != 0 {
		t.Fatalf("nothing should be written, got %q", out.String())
	}
}

// TestCmdCoachHistoryStoryJSONFails gives a fix times that read as the last
// and the first second JSON can write in their own zone but fall outside the
// years it can write once they are moved: the story cannot be marshalled, so
// the command reports that and writes nothing.
func TestCmdCoachHistoryStoryJSONFails(t *testing.T) {
	home := historyFixture(t)
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	far := time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("far", -23*3600))
	early := time.Date(0, 1, 1, 0, 0, 0, 0, time.FixedZone("early", 23*3600))
	rec, err := json.Marshal(coach.Record{
		Action: coach.ActionApplied, ID: "555555555555", Rule: coach.RuleShell,
		Target: filepath.Join(home, ".claude", "CLAUDE.md"), Label: "2026-11-01", Days: 7,
		Title: "Out of range", Change: "- synthetic change for 555555555555", AppliedAt: &far,
	})
	if err != nil {
		t.Fatal(err)
	}
	ver, err := json.Marshal(coach.Verdict{CheckedAt: early, ID: "555555555555", Outcome: coach.OutcomeHolding, Reason: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	for name, line := range map[string][]byte{"applied.jsonl": rec, "checks.jsonl": ver} {
		old, err := os.ReadFile(filepath.Join(coachDir, name))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(coachDir, name), string(old)+string(line)+"\n")
	}
	var out bytes.Buffer
	err = cmdCoachHistory(&out, []string{"555555555555", "--json"})
	if err == nil {
		t.Fatalf("a story JSON cannot write should be an error, output %q", out.String())
	}
	if !strings.Contains(err.Error(), "outside of range") {
		t.Fatalf("error %v should come from the marshalling", err)
	}
	if out.Len() != 0 {
		t.Fatalf("nothing should be written, got %q", out.String())
	}
}

// TestUnknownFixUnreadableGlobalRecords asks about a project ID while the
// global applied.jsonl cannot be read: the read error is returned instead of
// the unknown-ID message, since no global fix can be ruled in or out.
func TestUnknownFixUnreadableGlobalRecords(t *testing.T) {
	home := historyFixture(t)
	reports := filepath.Join(home, "claude-weekly-insights")
	writeFile(t, filepath.Join(reports, "coach", "applied.jsonl"), "{broken\n")
	_, want := coach.Records(reports)
	if want == nil {
		t.Fatal("a broken applied.jsonl should not read")
	}
	err := unknownFix(reports, filepath.Join(home, "proj"), "999999999999", nil)
	if err == nil {
		t.Fatal("an unreadable global applied.jsonl should be an error")
	}
	if err.Error() != want.Error() {
		t.Fatalf("error %q, want the read error %q", err, want)
	}
}

// TestUnknownFixUnreadableProjects asks about an ID while the projects
// recorded under reports cannot be listed: the read error comes back instead
// of the unknown-ID message, since no project's fix can be ruled in or out.
func TestUnknownFixUnreadableProjects(t *testing.T) {
	reports := t.TempDir()
	// A file where the coach directory belongs can be neither listed nor read.
	writeFile(t, filepath.Join(reports, "coach"), "not a directory\n")
	_, want := coach.RecordedProjects(reports)
	if want == nil {
		t.Fatal("a file where the coach directory belongs should not list")
	}
	err := unknownFix(reports, "", "999999999999", nil)
	if err == nil {
		t.Fatal("an unlistable coach directory should be an error")
	}
	if err.Error() != want.Error() {
		t.Fatalf("error %q, want the read error %q", err, want)
	}
}

// TestCmdCoachHistoryProjectsNoHome runs coach history --projects with no home
// directory to find: it fails with that error before reading anything and
// prints nothing.
func TestCmdCoachHistoryProjectsNoHome(t *testing.T) {
	t.Setenv("HOME", "")
	var out bytes.Buffer
	err := cmdCoachHistory(&out, []string{"--projects"})
	if err == nil {
		t.Fatalf("an undefined home should be an error, output %q", out.String())
	}
	if !strings.Contains(err.Error(), "HOME") {
		t.Fatalf("error %q should name HOME", err)
	}
	if out.Len() != 0 {
		t.Fatalf("nothing should be written, got %q", out.String())
	}
}

// TestCmdCoachHistoryProjectsJSONFails gives one project's fix a time that
// RFC3339 holds as written but that JSON cannot print once it is normalised,
// so the projects history cannot be marshalled: the command reports that and
// writes nothing.
func TestCmdCoachHistoryProjectsJSONFails(t *testing.T) {
	home := historyFixture(t)
	proj := filepath.Join(home, "proj")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(proj, "CLAUDE.md"), "# Theirs\n")
	far := time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("far", -(23*60+59)*60))
	b, err := json.Marshal(coach.Record{
		Action: coach.ActionApplied, ID: "666666666666", Rule: coach.RuleShell,
		Target: filepath.Join(proj, "CLAUDE.md"), Label: "2026-11-01", Days: 7,
		Title: "Out of range", Change: "- synthetic change for 666666666666", AppliedAt: &far,
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := json.Marshal(proj)
	if err != nil {
		t.Fatal(err)
	}
	// The record names its project by its target and by the field as well,
	// so the line belongs to that project and not to the global fixes.
	line := string(b[:len(b)-1]) + `,"project":` + string(p) + "}"
	applied := filepath.Join(home, "claude-weekly-insights", "coach", "applied.jsonl")
	old, err := os.ReadFile(applied)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, applied, string(old)+line+"\n")
	var out bytes.Buffer
	err = cmdCoachHistory(&out, []string{"--projects", "--json"})
	if err == nil {
		t.Fatalf("a time JSON cannot write should be an error, output %q", out.String())
	}
	if !strings.Contains(err.Error(), "year") {
		t.Fatalf("error %v should name the year out of range", err)
	}
	if out.Len() != 0 {
		t.Fatalf("nothing should be written, got %q", out.String())
	}
}
