package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// The fixes of storyFixture. storyProject is never created: the command reads
// nothing in it.
const (
	storyFix     = "5c0000000001"
	storySibling = "5c0000000002"
	storyOld     = "01d000000001"
	storyOwn     = "9e0000000001"
	storyProject = "/work/demo-app"
)

// storyFixture is a synthetic home that holds the reports directory and
// nothing else, every date in 2099. Globally: a fix proposed twice, applied,
// checked three times with one outcome, reworded, checked, reverted, proposed
// again and applied again; a sibling whose ID starts the same; and a fix
// whose two checks an older version wrote. For storyProject: one fix whose
// last check could not count the window. It returns the home.
func storyFixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	projectDir := filepath.Join(coachDir, "projects", coach.ProjectKey(storyProject))
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(home, ".claude", "CLAUDE.md")
	at := func(month, day int) *time.Time {
		x := time.Date(2099, time.Month(month), day, 9, 0, 0, 0, time.UTC)
		return &x
	}
	const title, change = "Read before editing", "- Read a file before editing or overwriting it."
	apply := func(id, label string, when *time.Time) coach.Record {
		return coach.Record{Action: coach.ActionApplied, ID: id, Rule: coach.RuleHarness, Target: md, AppliedAt: when,
			Label: label, Days: 7, Title: title, Change: change}
	}
	own := apply(storyOwn, "2099-01-11", at(1, 12))
	own.Target, own.Project = filepath.Join(storyProject, "CLAUDE.md"), storyProject
	writeLines(t, filepath.Join(coachDir, "applied.jsonl"), []coach.Record{
		apply(storyFix, "2099-01-11", at(1, 12)),
		apply(storySibling, "2099-01-11", at(1, 12)),
		own,
		{Action: coach.ActionReworded, ID: storyFix, Rule: coach.RuleHarness, Target: md, RewordedAt: at(2, 3), Label: "2099-01-11",
			Days: 7, Title: title, Change: "- Open a file before changing it.", Original: change},
		{Action: coach.ActionReverted, ID: storyFix, Rule: coach.RuleHarness, Target: md, RevertedAt: at(2, 10)},
		apply(storyFix, "2099-02-22", at(2, 23)),
		apply(storyOld, "2099-01-11", at(1, 12)),
	})

	before := &coach.WeekCount{Window: "2099-01-11", Count: 5}
	week := func(label string, n int) coach.WeekCount { return coach.WeekCount{Window: label, Count: n} }
	check := func(id string, when, since *time.Time, outcome, reason string, after ...coach.WeekCount) coach.Verdict {
		return coach.Verdict{CheckedAt: *when, ID: id, Rule: coach.RuleHarness, Title: title, AppliedAt: *since, Weeks: len(after),
			Present: true, Before: before, After: after, Outcome: outcome, Reason: reason}
	}
	reworded := check(storyFix+":reworded", at(2, 9), at(2, 3), coach.OutcomeNotYet, "no complete 7d window since it was reworded")
	reworded.Reworded = true
	var lines []string
	for _, v := range []coach.Verdict{
		check(storyFix, at(1, 19), at(1, 12), coach.OutcomeHolding, "5 to 3, within the noise floor", week("2099-01-18", 3)),
		check(storySibling, at(1, 19), at(1, 12), coach.OutcomeStuck, "5 to 0", week("2099-01-18", 0)),
		check(storyFix, at(1, 26), at(1, 12), coach.OutcomeHolding, "5 to 4, within the noise floor", week("2099-01-18", 3), week("2099-01-25", 4)),
		check(storyFix, at(2, 2), at(1, 12), coach.OutcomeHolding, "5 to 3, within the noise floor",
			week("2099-01-18", 3), week("2099-01-25", 4), week("2099-02-01", 3)),
		reworded,
		check(storyFix, at(3, 2), at(2, 23), coach.OutcomeStuck, "5 to 0", week("2099-03-01", 0)),
	} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	// Two lines as older versions wrote them: one with counts and none of the
	// later fields, one with an outcome and a reason only.
	lines = append(lines,
		`{"checked_at":"2099-01-19T09:00:00Z","id":"`+storyOld+`","rule":"R3","applied_at":"2099-01-12T09:00:00Z","weeks_observed":1,"present":true,"before":{"window":"2099-01-11","count":5},"after":[{"window":"2099-01-18","count":0}],"outcome":"stuck","reason":"5 to 0"}`,
		`{"checked_at":"2099-01-26T09:00:00Z","id":"`+storyOld+`","outcome":"removed","reason":"the fix is no longer in CLAUDE.md"}`)
	writeFile(t, filepath.Join(coachDir, "checks.jsonl"), strings.Join(lines, "\n")+"\n")

	counted := check(storyOwn, at(1, 19), at(1, 12), coach.OutcomeHolding, "5 to 4, within the noise floor", week("2099-01-18", 4))
	lost := check(storyOwn, at(1, 26), at(1, 12), coach.OutcomeUnmeasurable,
		"window 2099-01-25: some of its sessions are gone, and no saved week holds the project's numbers for it",
		week("2099-01-18", 4), week("2099-01-25", 0))
	lost.Incomplete = []coach.Incomplete{{Window: "2099-01-25", Of: "sessions", Read: 2, Expected: 4, Gap: coach.GapNotSaved}}
	counted.Project, lost.Project = storyProject, storyProject
	writeLines(t, filepath.Join(projectDir, "checks.jsonl"), []coach.Verdict{counted, lost})

	listed := []coach.Proposal{{ID: storyFix, Rule: coach.RuleHarness, Title: title, Change: change, Status: coach.StatusNew}}
	for _, label := range []string{"2099-01-04", "2099-01-11", "2099-02-15", "2099-02-22"} {
		b, _ := json.Marshal(coach.Result{Proposals: listed})
		writeFile(t, filepath.Join(coachDir, "proposals-7d-"+label+".json"), string(b))
	}
	b, _ := json.Marshal(coach.Result{Project: storyProject, Proposals: []coach.Proposal{
		{ID: storyOwn, Rule: coach.RuleHarness, Title: title, Change: change, Status: coach.StatusNew}}})
	for _, label := range []string{"2099-01-04", "2099-01-11"} {
		writeFile(t, filepath.Join(projectDir, "proposals-7d-"+label+".json"), string(b))
	}
	return home
}

func storyRun(args ...string) (string, error) {
	var out bytes.Buffer
	err := cmdCoachHistory(&out, args)
	return out.String(), err
}

// TestCoachHistoryWithoutIDUnchanged holds coach history and coach history
// --json without an ID, global, for a project and for every project, to
// golden files that the commit before coach history <id> wrote for this home.
func TestCoachHistoryWithoutIDUnchanged(t *testing.T) {
	storyFixture(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"history-no-id.txt", nil},
		{"history-no-id.json", []string{"--json"}},
		{"history-no-id-project.txt", []string{"--project", storyProject}},
		{"history-no-id-project.json", []string{"--project", storyProject, "--json"}},
		{"history-no-id-projects.txt", []string{"--projects"}},
		{"history-no-id-projects.json", []string{"--projects", "--json"}},
		{"history-no-id-projects.json", []string{"--json", "--projects"}},
	} {
		out, err := storyRun(c.args...)
		if err != nil {
			t.Fatalf("%q: %v", c.args, err)
		}
		golden(t, c.name, out)
	}
}

// TestCoachHistoryID is one fix's story in order: both proposed weeks it was
// not applied in, the apply, all three checks with one outcome, the
// rewording, the check of the new words, the revert, the week it was proposed
// again and the second apply with its check.
func TestCoachHistoryID(t *testing.T) {
	home := storyFixture(t)
	before := lstree(t, home)
	out, err := storyRun(storyFix)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "history-id.txt", out)
	var kinds []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		kinds = append(kinds, strings.Join(strings.Fields(line)[:2], " "))
	}
	want := []string{"proposed 2099-01-04", "applied 2099-01-12", "checked 2099-01-19", "checked 2099-01-26", "checked 2099-02-02",
		"reworded 2099-02-03", "checked 2099-02-09", "reverted 2099-02-10", "proposed 2099-02-15", "applied 2099-02-23", "checked 2099-03-02"}
	if !reflect.DeepEqual(kinds, want) {
		t.Errorf("events:\n%s", strings.Join(kinds, "\n"))
	}
	if n := strings.Count(out, "  holding  "); n != 3 {
		t.Errorf("%d of the three holding checks are printed:\n%s", n, out)
	}
	for _, line := range []string{
		storyFix + "  R3  Read before editing  R3:claude_md  applied, stuck\n",
		"applied 2099-01-12 (from 2099-01-11)\n",
		// The count is the latest window's, not the first one's.
		"checked 2099-01-26  holding  5 to 4  5 to 4, within the noise floor\n",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("missing %q in:\n%s", line, out)
		}
	}
	for _, args := range [][]string{{"--json", storyFix}, {storyFix, "--json"}} {
		js, err := storyRun(args...)
		if err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		golden(t, "history-id.json", js)
	}
	if lstree(t, home) != before {
		t.Error("coach history <id> changed the home")
	}
}

// TestCoachHistoryIDJSON: the fix's history as coach history --json has it,
// with the events added, each check with its verdict, and the last verdict
// from before the rewording still the first episode's.
func TestCoachHistoryIDJSON(t *testing.T) {
	storyFixture(t)
	all, err := storyRun("--json")
	if err != nil {
		t.Fatal(err)
	}
	var whole struct {
		Fixes []map[string]json.RawMessage `json:"fixes"`
	}
	if err := json.Unmarshal([]byte(all), &whole); err != nil {
		t.Fatal(err)
	}
	out, err := storyRun(storyFix, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var one map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &one); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range whole.Fixes {
		if string(f["id"]) != `"`+storyFix+`"` {
			continue
		}
		found = true
		for key, want := range f {
			var a, b any
			json.Unmarshal(want, &a)
			json.Unmarshal(one[key], &b)
			if !reflect.DeepEqual(a, b) {
				t.Errorf("key %s differs from coach history --json: %s", key, one[key])
			}
		}
	}
	if !found {
		t.Fatalf("the fix is not in coach history --json:\n%s", all)
	}
	var story struct {
		Episodes []struct {
			Reworded bool `json:"reworded"`
			Verdict  struct {
				CheckedAt string `json:"checked_at"`
			} `json:"verdict"`
		} `json:"episodes"`
		Events []struct {
			At      string          `json:"at"`
			Kind    string          `json:"kind"`
			Verdict json.RawMessage `json:"verdict"`
		} `json:"events"`
	}
	if err := json.Unmarshal([]byte(out), &story); err != nil {
		t.Fatal(err)
	}
	if len(story.Episodes) != 3 || story.Episodes[0].Verdict.CheckedAt != "2099-02-02T09:00:00Z" || !story.Episodes[1].Reworded ||
		story.Episodes[2].Verdict.CheckedAt != "2099-03-02T09:00:00Z" {
		t.Errorf("episodes: %+v", story.Episodes)
	}
	if len(story.Events) != 11 {
		t.Fatalf("%d events", len(story.Events))
	}
	for i, e := range story.Events {
		if e.At == "" || e.Kind == "" || (e.Kind == "checked") != (len(e.Verdict) > 0) {
			t.Errorf("event %d: %+v", i, e)
		}
	}
	if e := story.Events[5]; e.Kind != "reworded" || e.At != "2099-02-03T09:00:00Z" || story.Events[0].At != "2099-01-04" {
		t.Errorf("events: %+v", story.Events)
	}
}

// TestCoachHistoryIDOldLines: check lines written by older versions print
// what they hold, and no field they lack appears in the JSON.
func TestCoachHistoryIDOldLines(t *testing.T) {
	storyFixture(t)
	out, err := storyRun(storyOld)
	if err != nil {
		t.Fatal(err)
	}
	want := storyOld + "  R3  Read before editing  R3:claude_md  applied, removed\n" +
		"applied 2099-01-12 (from 2099-01-11)\n" +
		"checked 2099-01-19  stuck  5 to 0  5 to 0\n" +
		"checked 2099-01-26  removed  the fix is no longer in CLAUDE.md\n"
	if out != want {
		t.Errorf("old lines:\n%s", out)
	}
	js, err := storyRun(storyOld, "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"gap"`, `"saved"`, `"incomplete"`, `"project"`, `"metric"`} {
		if strings.Contains(js, key) {
			t.Errorf("%s was made up for an old line:\n%s", key, js)
		}
	}
}

// TestCoachHistoryIDProject: a project's fix is found only with --project
// and a global one only without, and a window that was not counted prints
// its word, never a 0.
func TestCoachHistoryIDProject(t *testing.T) {
	storyFixture(t)
	out, err := storyRun("--project", storyProject, storyOwn)
	if err != nil {
		t.Fatal(err)
	}
	want := "project " + storyProject + "\n" +
		storyOwn + "  R3  Read before editing  R3:project_claude_md  applied, holding\n" +
		"proposed 2099-01-04\n" +
		"applied 2099-01-12 (from 2099-01-11)\n" +
		"checked 2099-01-19  holding  5 to 4  5 to 4, within the noise floor\n" +
		"checked 2099-01-26  unmeasurable  5 to not saved  window 2099-01-25: some of its sessions are gone, and no saved week holds the project's numbers for it\n"
	if out != want {
		t.Errorf("project fix:\n%s", out)
	}
	if strings.Contains(out, "5 to 0") {
		t.Errorf("a window without a count prints a 0:\n%s", out)
	}
	if out, err := storyRun(storyOwn); err == nil || out != "" ||
		err.Error() != "no applied fix has the ID "+storyOwn+"; a project's fix has it: use --project '"+storyProject+"'" {
		t.Errorf("a project's fix without --project: %q, %v", out, err)
	}
	if out, err := storyRun(storyFix, "--project", storyProject); err == nil || out != "" ||
		err.Error() != "no applied fix has the ID "+storyFix+" in project "+storyProject+"; a global fix has it: leave out --project" {
		t.Errorf("a global fix with --project: %q, %v", out, err)
	}
	js, err := storyRun(storyOwn, "--project", storyProject, "--json")
	if err != nil || !strings.Contains(js, `"project": "`+storyProject+`"`) || !strings.Contains(js, `"gap": "not saved"`) {
		t.Errorf("project fix --json: %v\n%s", err, js)
	}
}

// TestCoachHistoryIDRefused: each refusal is an error with nothing printed.
func TestCoachHistoryIDRefused(t *testing.T) {
	home := storyFixture(t)
	before := lstree(t, home)
	const noID = "--projects shows every project and takes no ID: use coach history <id> --project DIR for one project's fix"
	const one = "usage: weekly-insights coach history [<id>] [--project DIR] [--json], or coach history --projects [--json]: one ID at a time"
	for _, c := range []struct {
		want string
		args []string
	}{
		{"no applied fix has the ID 5c00; IDs that start the same: " + storyFix + ", " + storySibling, []string{"5c00"}},
		{"no applied fix has the ID 5c00; IDs that start the same: " + storyFix + ", " + storySibling, []string{"--json", "5c00"}},
		{"no applied fix has the ID ffffffffffff", []string{"ffffffffffff"}},
		{"no applied fix has the ID ffffffffffff in project " + storyProject, []string{"ffffffffffff", "--project", storyProject}},
		{one, []string{storyFix, storySibling}},
		{one, []string{storyFix, "--json", storySibling}},
		{noID, []string{storyFix, "--projects"}},
		{noID, []string{storyFix, "--json", "--projects"}},
		{"--projects takes no directory: use --project DIR for one project", []string{"--projects", storyFix}},
		{"--project needs a directory", []string{storyFix, "--project", ""}},
	} {
		if out, err := storyRun(c.args...); err == nil || err.Error() != c.want || out != "" {
			t.Errorf("%q: %v\n%s", c.args, err, out)
		}
	}
	if lstree(t, home) != before {
		t.Error("a refused coach history wrote")
	}
}

// TestCoachHistoryIDReadsOnlyReports: with a CLAUDE.md, a transcript, a saved
// week and the project directory in place, and with all of them gone, the
// command prints the same bytes, and the reports directory is as it was.
func TestCoachHistoryIDReadsOnlyReports(t *testing.T) {
	home := storyFixture(t)
	project := filepath.Join(home, "work", "demo-app")
	reports := filepath.Join(home, "claude-weekly-insights")
	from := filepath.Join(reports, "coach", "projects", coach.ProjectKey(storyProject))
	to := filepath.Join(reports, "coach", "projects", coach.ProjectKey(project))
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	applied := filepath.Join(reports, "coach", "applied.jsonl")
	writeFile(t, applied, strings.ReplaceAll(readFile(t, applied), storyProject, project))
	claude := filepath.Join(home, ".claude")
	for path, text := range map[string]string{
		filepath.Join(claude, "CLAUDE.md"):                               "# Mine\n",
		filepath.Join(claude, "projects", "-work", "a.jsonl"):            "{}\n",
		filepath.Join(claude, "usage-data", "session-meta", "a.json"):    "{}\n",
		filepath.Join(claude, "usage-data", "weekly", "2099-01-18.json"): "{}\n",
		filepath.Join(project, "CLAUDE.md"):                              "# Project\n",
		filepath.Join(home, ".config", "weekly-insights", "config.json"): "{}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, text)
	}
	run := func() string {
		var all strings.Builder
		for _, args := range [][]string{{storyFix}, {storyFix, "--json"}, {storyOwn, "--project", project}, {storyOwn, "--project", project, "--json"}} {
			out, err := storyRun(args...)
			if err != nil {
				t.Fatalf("%q: %v", args, err)
			}
			all.WriteString(out)
		}
		return all.String()
	}
	kept := lstree(t, reports)
	with := run()
	for _, dir := range []string{claude, filepath.Join(home, "work"), filepath.Join(home, ".config")} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	if without := run(); without != with {
		t.Errorf("the output changed when everything outside the reports directory was gone:\n%s", without)
	}
	if lstree(t, reports) != kept {
		t.Error("coach history <id> changed the reports directory")
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 {
		t.Errorf("the home holds more than the reports directory: %v, %v", entries, err)
	}
}
