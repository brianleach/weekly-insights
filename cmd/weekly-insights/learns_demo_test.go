package main

import (
	"bytes"
	"encoding/json"
	"flag"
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
	"github.com/brianleach/weekly-insights/internal/window"
)

// updateGolden rewrites the demo's golden files from the synthetic fixture:
// go test ./cmd/weekly-insights -run TestLearnsDemo -update
var updateGolden = flag.Bool("update", false, "rewrite the Learns demo golden files")

// The demo's calendar. Every date sits in 2099 on purpose: coach apply
// --write stamps the real time, and coach check only compares windows that
// start after that stamp, so a seventh window in the future is the one that
// always comes after the apply, with no clock flag and no environment
// variable. The verdicts coach check writes at the real time also fall
// before every synthetic episode, so they never change the fixture's history.
var demoLabels = []string{"2099-01-04", "2099-01-11", "2099-01-18", "2099-01-25", "2099-02-01", "2099-02-08"}

const (
	demoCurrent = "2099-02-08"
	demoNext    = "2099-02-15"
	// demoPrivate is the user's own CLAUDE.md text; it must never reach the
	// model.
	demoPrivate = "- Private note: the staging box reboots on Fridays."
	// demoCorrection is the correction the user typed in two sessions.
	demoCorrection = "Use the Makefile targets, not raw go commands."
	// demoRejected is the earlier drafted fix for the friction gap that the
	// user reverted; it goes to the next draft as rejected wording.
	demoRejected = "- Ask which approach the user wants before writing any code."
	// demoDrafted is the change the recorded reply drafts for that gap.
	demoDrafted = "- Before a change that touches more than one file, state the approach in one line and wait for a yes."
)

// demoSession is the ID of synthetic session n (1 to 12).
func demoSession(n int) string { return fmt.Sprintf("%08x-1111-4111-8111-%012x", 0xa0000000+n, n) }

// demoWindow is a hand-written 7-day snapshot ending on label.
func demoWindow(label string, wrongApproach int) snapshot.Snapshot {
	end, _ := time.Parse("2006-01-02", label)
	end = end.Add(24*time.Hour - time.Second)
	return snapshot.Snapshot{
		Window: snapshot.Window{Label: label, Days: 7,
			Start: end.AddDate(0, 0, -7).Format(time.RFC3339), End: end.Format(time.RFC3339)},
		Sessions: snapshot.Sessions{Substantive: 12, WithFacets: 10, FacetSource: map[string]int{store.SourceCanonical: 10}},
		Friction: map[string]int{"wrong_approach": wrongApproach},
		Rates:    map[string]float64{},
	}
}

// demoFixture is the Learns demo's synthetic home. The first five weeks are
// hand-written snapshots; the sixth, the current window, is twelve sessions
// with session-meta, canonical facets for ten of them and transcripts for
// three, aggregated by the same code week runs. The history in applied.jsonl
// and checks.jsonl gives each kind of fix the record the demo needs. It
// returns the home, the --root flag and the current window's rule proposals
// as they rank without history.
func demoFixture(t *testing.T) (home string, root string, plain coach.Result) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	claude := filepath.Join(home, ".claude")
	root = filepath.Join(claude, "usage-data")
	projects := filepath.Join(claude, "projects", "-work-app")
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	for _, d := range []string{filepath.Join(root, "session-meta"), filepath.Join(root, "weekly-facets"),
		filepath.Join(root, "weekly"), projects, coachDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for i, label := range demoLabels[:5] {
		b, _ := json.Marshal(demoWindow(label, 3+i%2))
		writeFile(t, filepath.Join(root, "weekly", snapshot.FileName(label, 7)), string(b))
	}

	details := map[int]string{
		1: "Took the wrong approach: rewrote /work/app/internal/parse.go wholesale when a one-line fix was asked for",
		2: "Wrong approach to the cache layer, see https://tracker.example.com/issues/12",
		3: "Started a schema migration before agreeing the approach",
		4: "Picked a new library instead of the existing helper",
	}
	for n := 1; n <= 12; n++ {
		id := demoSession(n)
		start := time.Date(2099, 2, 2, 9, 0, 0, 0, time.UTC).Add(time.Duration(n-1) * 12 * time.Hour)
		writeFile(t, filepath.Join(root, "session-meta", id+".json"), fmt.Sprintf(
			`{"session_id":%q,"project_path":"/work/app","start_time":%q,"duration_minutes":30,"user_message_count":10}`,
			id, start.Format(time.RFC3339)))
		if n > 10 {
			continue
		}
		f := map[string]any{"session_id": id, "underlying_goal": "fix", "goal_categories": map[string]int{"bug_fixing": 1},
			"outcome": "fully_achieved", "user_satisfaction_counts": map[string]int{"satisfied": 1},
			"claude_helpfulness": "very_helpful", "session_type": "single_task", "friction_counts": map[string]int{},
			"primary_success": "none", "brief_summary": "fixed"}
		if d, ok := details[n]; ok {
			f["friction_counts"] = map[string]int{"wrong_approach": 1}
			f["friction_detail"] = d
		}
		if n == 5 || n == 6 {
			f["user_corrections"] = []string{demoCorrection}
		}
		b, _ := json.Marshal(f)
		writeFile(t, filepath.Join(root, "weekly-facets", id+".json"), string(b))
	}

	denied := "Permission for this action has been denied by the auto mode classifier. Reason: [Scope]"
	for _, n := range []int{7, 8, 9} {
		var lines []string
		k := 0
		fail := func(tool, input, text string) {
			k++
			lines = append(lines,
				fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t%d","name":%q,"input":%s}]}}`, k, tool, input),
				fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t%d","is_error":true,"content":%q}]}}`, k, text))
		}
		fail("Edit", `{"file_path":"/work/app/main.go"}`, "<tool_use_error>File has not been read yet. Read it first before writing to it.</tool_use_error>")
		fail("Bash", `{"command":"make deploy"}`, denied)
		fail("Bash", `{"command":"git log --oneline"}`, denied)
		fail("Bash", `{"command":"cat notes/todo.txt"}`, "cat: notes/todo.txt: No such file or directory")
		fail("Bash", `{"command":"sed -i s/a/b/ config.yaml"}`, "PreToolUse:Bash hook error: [hooks/guard.sh]: Blocked: config files are read-only here")
		writeFile(t, filepath.Join(projects, demoSession(n)+".jsonl"), strings.Join(lines, "\n")+"\n")
	}

	p, err := store.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	end, _ := time.Parse("2006-01-02", demoCurrent)
	snap, fails, err := weekAggregate(p, window.Options{Days: 7, End: end.Add(24*time.Hour - time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	plain = coach.Propose(coach.Input{Current: snap, Failures: fails})

	md := filepath.Join(claude, "CLAUDE.md")
	at := func(month, day int) *time.Time {
		x := time.Date(2099, time.Month(month), day, 9, 0, 0, 0, time.UTC)
		return &x
	}
	applied := func(id, rule, title, change string, when *time.Time) coach.Record {
		return coach.Record{Action: coach.ActionApplied, ID: id, Rule: rule, Target: md, AppliedAt: when,
			Label: when.Format("2006-01-02"), Days: 7, Title: title, Change: change}
	}
	reverted := func(id, rule string, when *time.Time) coach.Record {
		return coach.Record{Action: coach.ActionReverted, ID: id, Rule: rule, Target: md, RevertedAt: when}
	}
	sleep := "- Do not wait with sleep loops or chained sleeps. Run long commands in the background and check on them."
	verify := "- Keep each shell call to one plain command, with no cd prefix or chaining, so the harness can verify it."
	cmdNF := "- Before relying on a command, check it exists with command -v, and use the tools the project documents."
	note := func(cmd string) string {
		return "- The permission classifier keeps denying `" + cmd + "` commands. Use a read-only alternative or ask the user first."
	}
	r1 := ""
	for _, pr := range plain.Proposals {
		if pr.Rule == coach.RuleCorrection {
			r1 = pr.ID
		}
	}
	if r1 == "" {
		t.Fatalf("the fixture fires no R1 proposal: %+v", plain.Proposals)
	}
	r1Change := fmt.Sprintf("- Recurring correction, follow it without being reminded: %q", demoCorrection)
	earlier := applied("d00000000001", coach.RuleDrafted, "Ask before coding", demoRejected, at(1, 12))
	earlier.Source = coach.SourceModel
	earlier.Metric = &coach.Metric{Kind: coach.MetricFriction, Key: "wrong_approach"}
	writeLines(t, filepath.Join(coachDir, "applied.jsonl"), []coach.Record{
		// R3:claude_md: two sibling harness fixes, one stuck, one holding.
		applied("3a0000000001", coach.RuleHarness, "No sleep chains", sleep, at(1, 5)),
		applied("3a0000000002", coach.RuleHarness, "Keep commands verifiable", verify, at(1, 12)),
		// R4:claude_md: three notes, reverted, regressed and removed.
		applied("4a0000000001", coach.RuleDenied, "Rethink a denied command", note("docker"), at(1, 5)),
		reverted("4a0000000001", coach.RuleDenied, at(1, 8)),
		applied("4a0000000002", coach.RuleDenied, "Rethink a denied command", note("kubectl"), at(1, 12)),
		applied("4a0000000003", coach.RuleDenied, "Rethink a denied command", note("terraform"), at(1, 19)),
		// R1: this week's correction, reverted twice.
		applied(r1, coach.RuleCorrection, "Recurring correction", r1Change, at(1, 5)),
		reverted(r1, coach.RuleCorrection, at(1, 6)),
		applied(r1, coach.RuleCorrection, "Recurring correction", r1Change, at(1, 19)),
		reverted(r1, coach.RuleCorrection, at(1, 20)),
		// R5:claude_md: one decided fix, a history too thin to move.
		applied("5a0000000001", coach.RuleShell, "Check a command exists first", cmdNF, at(1, 12)),
		// M1:friction:wrong_approach: an earlier draft the user reverted.
		earlier,
		reverted("d00000000001", coach.RuleDrafted, at(1, 14)),
	})
	verdict := func(id, rule, outcome string, when *time.Time) coach.Verdict {
		return coach.Verdict{CheckedAt: *when, ID: id, Rule: rule, Outcome: outcome, Reason: "synthetic history"}
	}
	writeLines(t, filepath.Join(coachDir, "checks.jsonl"), []coach.Verdict{
		verdict("3a0000000001", coach.RuleHarness, coach.OutcomeStuck, at(1, 19)),
		// Three holding lines for one episode: the history counts it once.
		verdict("3a0000000002", coach.RuleHarness, coach.OutcomeHolding, at(1, 19)),
		verdict("3a0000000002", coach.RuleHarness, coach.OutcomeHolding, at(1, 26)),
		verdict("3a0000000002", coach.RuleHarness, coach.OutcomeHolding, at(2, 2)),
		verdict("4a0000000002", coach.RuleDenied, coach.OutcomeRegressed, at(1, 26)),
		verdict("4a0000000003", coach.RuleDenied, coach.OutcomeRemoved, at(2, 2)),
		verdict("5a0000000001", coach.RuleShell, coach.OutcomeStuck, at(1, 26)),
	})
	block := func(id, change string) string {
		return "<!-- weekly-insights:" + id + " 2099-01-05 -->\n" + change + "\n"
	}
	writeFile(t, md, "# Mine\n\n"+demoPrivate+"\n\n"+coach.ManagedHeading+"\n\n"+block("3a0000000001", sleep)+
		block("3a0000000002", verify)+block("4a0000000002", note("kubectl"))+block("5a0000000001", cmdNF))
	writeFile(t, filepath.Join(claude, "settings.json"), `{"permissions":{"allow":["Bash(make test:*)","Bash(git log:*)"]}}`)
	return home, root, plain
}

// demoReply is the recorded model reply: prose around one JSON object with a
// valid draft, a draft carrying an HTML comment, and a draft for a gap that
// does not exist.
func demoReply(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "learns-draft-reply.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// demoFakes writes two stand-ins for claude: one that copies its stdin to a
// file and prints the recorded reply, and one that only writes a sentinel.
func demoFakes(t *testing.T, reply string) (fake, stdin, sentinelFake, sentinel string) {
	t.Helper()
	dir := t.TempDir()
	stdin, sentinel = filepath.Join(dir, "stdin"), filepath.Join(dir, "ran")
	replyFile := filepath.Join(dir, "reply")
	writeFile(t, replyFile, reply)
	fake, sentinelFake = filepath.Join(dir, "claude"), filepath.Join(dir, "claude-sentinel")
	for path, script := range map[string]string{
		fake:         "#!/bin/sh\ncat > " + stdin + "\ncat " + replyFile + "\n",
		sentinelFake: "#!/bin/sh\ntouch " + sentinel + "\nexit 1\n",
	} {
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return fake, stdin, sentinelFake, sentinel
}

// golden compares got with testdata/name, or rewrites it under -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("output differs from %s; rerun with -update if the change is intended\n--- got ---\n%s--- want ---\n%s", path, got, want)
	}
}

// reApplyDate is the date apply stamps into a new managed comment.
var reApplyDate = regexp.MustCompile(`(?m)^(\+<!-- weekly-insights:[0-9a-f]{12} )\d{4}-\d{2}-\d{2}`)

// mask replaces what differs from run to run: the temp home and the date
// apply stamps.
func mask(s, home string) string {
	return reApplyDate.ReplaceAllString(strings.ReplaceAll(s, home, "$HOME"), "${1}<today>")
}

// demoLine is the proposal line of the coach text output whose ID is id.
func demoLine(out, id string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "["+id+"]") {
			return l
		}
	}
	return ""
}

// TestLearnsDemo is the coach that learns, end to end, over a synthetic
// six-week history and a recorded claude -p reply. Run it with -v to read
// it as the demo.
func TestLearnsDemo(t *testing.T) {
	home, root, plain := demoFixture(t)
	fake, stdinFile, sentinelFake, sentinel := demoFakes(t, demoReply(t))
	win := []string{"--root", root, "--days", "7", "--end", demoCurrent}
	ids := map[string]string{}
	for _, p := range plain.Proposals {
		ids[p.Rule+":"+p.Target] = p.ID
	}
	r3, r4note, r4allow, r5, r1 := ids["R3:claude_md"], ids["R4:claude_md"], ids["R4:settings_allow"], ids["R5:claude_md"], ids["R1:claude_md"]
	if r3 == "" || r4note == "" || r4allow == "" || r5 == "" || r1 == "" || len(plain.Proposals) != 5 {
		t.Fatalf("the fixture's rule proposals: %+v", plain.Proposals)
	}

	t.Log("step 1: coach history over six weeks of applied fixes")
	history := func() string {
		var b bytes.Buffer
		if err := cmdCoachHistory(&b, nil); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	hist := history()
	t.Logf("$ weekly-insights coach history\n%s", hist)
	golden(t, "learns-history.txt", hist)
	if again := history(); again != hist {
		t.Errorf("coach history is not deterministic:\n%s", again)
	}
	h, err := loadHistory(filepath.Join(home, "claude-weekly-insights"))
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := h.ByKind("R3:claude_md"); k.Holding != 1 || k.Stuck != 1 || k.Decided != 2 {
		t.Errorf("three holding lines for one episode did not count once: %+v", k)
	}

	t.Log("step 2: coach --draft ranks the rules' proposals and one model draft by what stuck before")
	args := append(append([]string{}, win...), "--draft", "--all", "--claude", fake)
	run := func() (string, string) {
		out, err := captureStdout(t, func() error { return cmdCoach(args) })
		if err != nil {
			t.Fatal(err)
		}
		sent, err := os.ReadFile(stdinFile)
		if err != nil {
			t.Fatal(err)
		}
		return out, string(sent)
	}
	out, sent := run()
	t.Logf("$ weekly-insights coach --days 7 --draft --all --claude <fake>\n%s", out)
	res, _, err := coach.LoadProposals(filepath.Join(home, "claude-weekly-insights"), "")
	if err != nil {
		t.Fatal(err)
	}
	var m1 coach.Proposal
	drafted := 0
	for _, p := range res.Proposals {
		if p.Rule == coach.RuleDrafted {
			m1, drafted = p, drafted+1
		}
	}
	if drafted != 1 || strings.Count(out, "[model-drafted]") != 1 || m1.Change != demoDrafted {
		t.Fatalf("want exactly one model-drafted proposal, got %d: %+v", drafted, m1)
	}
	type row struct{ id, status, state string }
	want := []row{
		{r3, coach.StatusNew, coach.StateBoosted},
		{m1.ID, coach.StatusNew, coach.StateThinHistory},
		{r5, coach.StatusNew, coach.StateThinHistory},
		{r4note, coach.StatusNew, coach.StateDemoted},
		{r4allow, coach.StatusAlreadyPresent, coach.StateThinHistory},
	}
	if len(res.Proposals) != len(want) {
		t.Fatalf("proposals %+v", res.Proposals)
	}
	for i, w := range want {
		p := res.Proposals[i]
		if p.ID != w.id || p.Status != w.status || p.Learning == nil || p.Learning.State != w.state {
			t.Errorf("rank %d: %s %s %+v, want %+v", i+1, p.ID, p.Status, p.Learning, w)
		}
		if line := demoLine(out, w.id); !strings.HasPrefix(line, fmt.Sprintf("%d. [%s]", i+1, w.id)) {
			t.Errorf("rank %d printed as %q", i+1, line)
		}
	}
	if len(res.Suppressed) != 1 || res.Suppressed[0].ID != r1 {
		t.Fatalf("suppressed %+v, want only the R1 proposal", res.Suppressed)
	}
	for _, line := range []string{
		"learned:  boosted x1.5, base 6: kind R3:claude_md stuck 1, holding 1 of 2 decided",
		"learned:  thin_history x1, base 4: 1 decided fix of this kind; 2 are needed before history moves the rank; " +
			"model drafts overall: 0 stuck, 1 rejected of 1 decided",
		"learned:  thin_history x1, base 3: 1 decided fix of this kind; 2 are needed before history moves the rank",
		"learned:  demoted x0.25, base 3: kind R4:claude_md regressed 1, removed 1, reverted 1 of 3 decided",
		"learned:  thin_history x1, base 3: 0 decided fixes of this kind; 2 are needed before history moves the rank",
		"\nsuppressed:\n- [" + r1 + "] R1 Recurring correction",
		"suppressed: this fix was removed or reverted 2 times, apply it by ID to override",
		"note: draft for gap failure:hook_blocked:guard.sh dropped: change holds an HTML comment marker",
		`note: draft for unknown gap "failure:mcp_error:tracker" dropped`,
	} {
		if !strings.Contains(out, line) {
			t.Errorf("coach output lacks %q", line)
		}
	}

	t.Log("step 3: the exact bytes the fake model received")
	t.Logf("stdin:\n%s", sent)
	golden(t, "learns-draft-stdin.txt", sent)
	for _, never := range []string{demoPrivate, "Private note", "/work/app", "a00000", "1111-4111", "Makefile",
		"File has not been read", "make deploy", "notes/todo.txt", "sleep loops", "kubectl", "# Mine", "tracker.example.com"} {
		if strings.Contains(sent, never) {
			t.Errorf("stdin carries %q", never)
		}
	}
	if !strings.Contains(sent, coach.RejectedDraftLabel+": "+demoRejected+"\n") {
		t.Errorf("stdin lacks the rejected earlier draft under its label")
	}
	if out2, sent2 := run(); out2 != out || sent2 != sent {
		t.Errorf("a second run of step 2 differs:\n%s\n%s", out2, sent2)
	}

	t.Log("step 4: coach apply of the drafted fix, dry run, then --write")
	before := tree(t, home)
	var diff bytes.Buffer
	if err := cmdCoachApply(&diff, "apply", []string{m1.ID}); err != nil {
		t.Fatal(err)
	}
	t.Logf("$ weekly-insights coach apply %s\n%s", m1.ID, mask(diff.String(), home))
	golden(t, "learns-apply-diff.txt", mask(diff.String(), home))
	if !equalTrees(before, tree(t, home)) {
		t.Fatal("the dry run changed a file")
	}
	var wrote bytes.Buffer
	if err := cmdCoachApply(&wrote, "apply", []string{m1.ID, "--write"}); err != nil {
		t.Fatal(err)
	}
	t.Logf("$ weekly-insights coach apply %s --write\n%s", m1.ID, mask(wrote.String(), home))
	md, _ := os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md"))
	if !regexp.MustCompile(`<!-- weekly-insights:` + m1.ID + ` \d{4}-\d{2}-\d{2} model-drafted -->\n` + regexp.QuoteMeta(demoDrafted) + "\n").Match(md) {
		t.Errorf("CLAUDE.md lacks the model-drafted block:\n%s", md)
	}
	recs, err := coach.Records(filepath.Join(home, "claude-weekly-insights"))
	if err != nil {
		t.Fatal(err)
	}
	last := recs[len(recs)-1]
	if last.ID != m1.ID || last.Source != coach.SourceModel || last.Metric == nil || last.Metric.GapKey() != "friction:wrong_approach" ||
		last.Label != demoCurrent {
		t.Errorf("applied record %+v", last)
	}
	if fi, err := os.Stat(last.Backup); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("backup %q: %v", last.Backup, err)
	}

	t.Log("step 5: a week later wrong_approach fell; coach check, coach history and the next draft learn from it")
	next := demoWindow(demoNext, 1)
	// Every session of it has facets, or the rate would not be judged.
	next.Sessions.Substantive = next.Sessions.WithFacets
	b, _ := json.Marshal(next)
	writeFile(t, filepath.Join(root, "weekly", snapshot.FileName(demoNext, 7)), string(b))
	var check bytes.Buffer
	if err := cmdCoachCheck(&check, []string{"--root", root}); err != nil {
		t.Fatal(err)
	}
	// The synthetic sibling fixes carry no baseline, so check calls them
	// unmeasurable; its verdicts are stamped at the real time, before their
	// 2099 episodes, so the history above is unchanged.
	t.Logf("$ weekly-insights coach check\n%s", mask(check.String(), home))
	latest, err := coach.LatestVerdicts(filepath.Join(home, "claude-weekly-insights"))
	if err != nil {
		t.Fatal(err)
	}
	if v := latest[m1.ID]; v.Outcome != coach.OutcomeStuck || v.Reason != "0.4/session to 0.1/session" {
		t.Errorf("drafted fix verdict %+v", v)
	}
	hist = history()
	t.Logf("$ weekly-insights coach history\n%s", hist)
	h, err = loadHistory(filepath.Join(home, "claude-weekly-insights"))
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := h.ByKind("M1:friction:wrong_approach"); k.Stuck != 1 || k.Reverted != 1 || k.Fixes != 2 {
		t.Errorf("kind M1:friction:wrong_approach %+v", k)
	}
	if k, _ := h.ByKind("R3:claude_md"); k.Holding != 1 || k.Stuck != 1 {
		t.Errorf("the real-time check changed the synthetic history: %+v", k)
	}
	dry, err := captureStdout(t, func() error {
		return cmdCoach(append(append([]string{}, win...), "--draft", "--dry-run", "--claude", sentinelFake))
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("$ weekly-insights coach --days 7 --draft --dry-run\n%s", dry)
	if !strings.Contains(dry, coach.WorkedDraftLabel+": "+demoDrafted+"\n") ||
		!strings.Contains(dry, coach.RejectedDraftLabel+": "+demoRejected+"\n") {
		t.Errorf("the next draft input lacks the stuck or the rejected wording")
	}

	t.Log("step 6: week --coach-draft builds the bundle; without the flag the step is skipped and nothing runs")
	weekArgs := append(append([]string{}, win...), "--skip-insights", "--skip-extract")
	if _, err := captureStdout(t, func() error { return cmdWeek(append(weekArgs, "--coach-draft", "--claude", fake)) }); err != nil {
		t.Fatalf("week --coach-draft: %v", err)
	}
	bundle := filepath.Join(home, "claude-weekly-insights", "week-7d-"+demoCurrent)
	m := readBundle(t, bundle)
	steps := map[string]weekStep{}
	for _, s := range m.Steps {
		steps[s.Name] = s
	}
	t.Logf("bundle.json coach-draft step: %+v", steps["coach-draft"])
	if s := steps["coach-draft"]; s.Status != "ok" || s.Reason != "2 gap(s), 1 draft(s) kept" {
		t.Errorf("coach-draft step %+v", s)
	}
	page, err := os.ReadFile(filepath.Join(bundle, "coach.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `<span class="badge">model-drafted</span>`) ||
		!strings.Contains(string(page), `<p class="learned">learned: boosted x1.5`) {
		t.Errorf("coach.html lacks the badge or the learned lines:\n%s", page)
	}
	if _, err := captureStdout(t, func() error { return cmdWeek(append(weekArgs, "--claude", sentinelFake)) }); err != nil {
		t.Fatalf("week: %v", err)
	}
	for _, s := range readBundle(t, bundle).Steps {
		if s.Name == "coach-draft" {
			t.Logf("without --coach-draft: %+v", s)
			if s.Status != "skipped" || !strings.Contains(s.Reason, "off by default") {
				t.Errorf("coach-draft step %+v", s)
			}
		}
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("a run without --draft or --coach-draft executed claude")
	}

	t.Log("step 7: suppression filters the list but never blocks an explicit choice")
	var sup bytes.Buffer
	if err := cmdCoachApply(&sup, "apply", []string{r1}); err != nil {
		t.Fatal(err)
	}
	t.Logf("$ weekly-insights coach apply %s\n%s", r1, mask(sup.String(), home))
	if !strings.Contains(sup.String(), "+- Recurring correction, follow it without being reminded:") ||
		!strings.Contains(sup.String(), "dry run: nothing was written") {
		t.Errorf("apply of the suppressed ID:\n%s", sup.String())
	}
}
