package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/window"
)

func sessionID(n int) string { return fmt.Sprintf("%08x-1111-4111-8111-111111111111", n) }

func (h *projectHome) transcript(n int) string {
	return filepath.Join(h.claude, "projects", "-work", sessionID(n)+".jsonl")
}

// facets replaces a session's canonical facets.
func (h *projectHome) facets(n int, f map[string]any) {
	h.t.Helper()
	b, _ := json.Marshal(f)
	writeFile(h.t, filepath.Join(h.root, "weekly-facets", sessionID(n)+".json"), string(b))
}

// corrected adds a session whose facets hold quote and whose transcript is an
// answer with a command, then said, the content of a user entry.
func (h *projectHome) corrected(at time.Time, quote string, said any) {
	h.t.Helper()
	h.add(h.project, at, nil)
	h.facets(h.sessions, map[string]any{"user_corrections": []string{quote}})
	content, _ := json.Marshal(said)
	writeFile(h.t, h.transcript(h.sessions), fmt.Sprintf(`{"type":"user","timestamp":%[1]q,"message":{"content":"Build it."}}
{"type":"assistant","timestamp":%[1]q,"message":{"id":"m1","content":[{"type":"text","text":"Building."}]}}
{"type":"assistant","timestamp":%[1]q,"message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go build ./..."}}]}}
{"type":"user","timestamp":%[1]q,"message":{"content":%[2]s}}
`, at.Format(time.RFC3339), content))
}

var (
	thisWeek = time.Date(2026, 1, 8, 10, 0, 0, 0, time.UTC)
	lastWeek = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
)

// TestCoachShowOpensACorrection has the correction once this week in other
// punctuation, once this week in a tool result only, and once the week before.
func TestCoachShowOpensACorrection(t *testing.T) {
	h := newProjectHome(t)
	const quote = "Use make, not go build."
	h.corrected(thisWeek, quote, "please use MAKE -- not 'go build'!\nIt sets the version.")
	h.corrected(thisWeek.Add(time.Hour), quote, []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": quote}})
	h.corrected(lastWeek, quote, quote)
	p := byRule(h.coach("--project", h.project), coach.RuleCorrection)[0]
	before := lstree(t, h.home)
	out, err := captureStdout(t, func() error { return cmdCoach([]string{"show", "--project", h.project, p.ID}) })
	if err != nil {
		t.Fatal(err)
	}
	in := "  in " + h.project + "\n"
	answer := "   before it, Claude said:\n      Building.\n   before it, Claude ran Bash:\n      go build ./...\n"
	want := "\n1. 2026-01-01  session " + sessionID(3) + in + answer + "   you wrote, 2026-01-01 10:00 UTC:\n      Use make, not go build.\n" +
		"\n2. 2026-01-08  session " + sessionID(1) + in + answer + "   you wrote, 2026-01-08 10:00 UTC:\n      please use MAKE -- not 'go build'!\n      It sets the version.\n" +
		"\n3. 2026-01-08  session " + sessionID(2) + in + "   not found in the turns read, as saved:\n      Use make, not go build.\n" +
		"\nthe quote is shown in 2 of 3 sessions counted in the proposal\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("got\n%s\nwant the end\n%s", out, want)
	}
	if lstree(t, h.home) != before {
		t.Error("coach show wrote something")
	}

	if err := os.Remove(h.transcript(1)); err != nil {
		t.Fatal(err)
	}
	// Another session with the ID's start and without the quote is not meant.
	writeFile(t, strings.Replace(h.transcript(3), "-1111-", "-2222-", 1), "")
	out, err = show("--project", h.project, p.ID)
	if err != nil || !strings.HasSuffix(out, "\nthe quote is shown in 1 of 3 sessions counted in the proposal\nno transcript left to read for 1 of 3 sessions: 00000001\n") ||
		strings.Contains(out, "-2222-") || strings.Contains(out, sessionID(1)) {
		t.Errorf("one lost: %v\n%s", err, out)
	}
	// A directory in place of a transcript opens but cannot be read.
	if err := os.Mkdir(h.transcript(1), 0o700); err != nil {
		t.Fatal(err)
	}
	if again, err := show("--project", h.project, p.ID); err != nil || again != out {
		t.Errorf("one unreadable: %v\n%s", err, again)
	}
}

func TestCoachShowOpensACutCorrection(t *testing.T) {
	h := newProjectHome(t)
	long := strings.Repeat("Run the tests\n\nfirst. ", 10) + "Unconditionally."
	h.corrected(thisWeek, long, strings.ToUpper(long))
	h.corrected(thisWeek, long, strings.ToUpper(long))
	p := byRule(h.coach("--project", h.project), coach.RuleCorrection)[0]
	out, err := show("--project", h.project, p.ID)
	if err != nil || strings.Count(out, "UNCONDITIONALLY.") != 2 || !strings.Contains(out, "shown in 2 of 2 sessions") {
		t.Errorf("%v\n%s", err, out)
	}
}

// risingFriction is three windows of ten sessions in which more and more
// claims go unverified, 2, 3 and 4 of ten in the project, the same number in
// another project and one session in each with another label.
func risingFriction(t *testing.T) *projectHome {
	h := newProjectHome(t)
	for w, end := range []time.Time{time.Date(2025, 12, 27, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC), time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)} {
		for i := 0; i < 10; i++ {
			for _, dir := range []string{h.project, h.work("other")} {
				friction := map[string]int{}
				if i < 2+w {
					friction["unverified_claim"] = 1
				}
				if i == 9 {
					friction["wrong_approach"] = 1
				}
				h.add(dir, end.Add(-time.Duration(i+1)*time.Hour), friction)
			}
		}
		day := end.Truncate(24 * time.Hour).Add(24*time.Hour - time.Second)
		if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: day, IncludeScratch: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

var shownSession = regexp.MustCompile(`(?m)^\d+\. .*  session ([0-9a-f]{8})`)

func shownSessions(out string) []string {
	var ids []string
	for _, m := range shownSession.FindAllStringSubmatch(out, -1) {
		ids = append(ids, m[1])
	}
	slices.Sort(ids)
	return ids
}

func TestCoachShowListsFrictionSessions(t *testing.T) {
	h := risingFriction(t)
	// The current window is sessions 41 to 60, the project's the odd ones.
	mine := []string{"00000029", "0000002b", "0000002d", "0000002f"}
	both := []string{"00000029", "0000002a", "0000002b", "0000002c", "0000002d", "0000002e", "0000002f", "00000030"}
	h.facets(41, map[string]any{"friction_counts": map[string]int{"unverified_claim": 1}, "friction_detail": "Said the tests passed without running them.",
		"user_corrections": []string{"You did not run them."}})
	writeFile(t, h.transcript(41), `{"type":"assistant","message":{"content":[{"type":"text","text":"All green."}]}}
{"type":"user","message":{"content":"you did NOT run them"}}
`)
	for name, c := range map[string]struct {
		flags []string
		want  []string
	}{"global": {nil, both}, "project": {[]string{"--project", h.project}, mine}} {
		ps := byRule(h.coach(c.flags...), coach.RuleFriction)
		if len(ps) != 1 || !slices.Equal(ps[0].Evidence.SessionIDs, c.want) {
			t.Fatalf("%s: %+v", name, ps)
		}
		text, err := captureStdout(t, func() error { return cmdCoach(h.args(c.flags...)) })
		if err != nil || !strings.Contains(text, "\n   sessions: "+strings.Join(c.want, ", ")+"\n") {
			t.Errorf("%s: no sessions line: %v\n%s", name, err, text)
		}
		before := lstree(t, h.home)
		out, err := show(append(c.flags, ps[0].ID)...)
		if err != nil || !slices.Equal(shownSessions(out), c.want) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		for _, want := range []string{"\nfriction is counted per session, so this lists sessions, not moments\n",
			"  session " + sessionID(41) + "  in " + h.project + "\n   what the extraction noted:\n      Said the tests passed without running them.\n" +
				"   corrections in this session, not tied to that friction:\n   before it, Claude said:\n      All green.\n" +
				"   you wrote, time not recorded:\n      you did NOT run them\n",
			fmt.Sprintf("\n%[1]d of %[1]d sessions named in the proposal shown; their facets count unverified_claim %[1]d times, the proposal 0.40 a session with facets\n", len(c.want))} {
			if !strings.Contains(out, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, out)
			}
		}
		if lstree(t, h.home) != before {
			t.Errorf("%s: coach show wrote something", name)
		}
	}
}

// TestCoachShowFrictionFromWhatIsLeft takes away one source after the other.
func TestCoachShowFrictionFromWhatIsLeft(t *testing.T) {
	h := risingFriction(t)
	id := byRule(h.coach("--project", h.project), coach.RuleFriction)[0].ID
	facets := func(n int) string { return filepath.Join(h.root, "weekly-facets", sessionID(n)+".json") }
	meta := func(n int) string { return filepath.Join(h.root, "session-meta", sessionID(n)+".json") }
	for _, p := range []string{
		h.transcript(41),           // the caches still know it
		h.transcript(43), meta(43), // only its facets are left
		h.transcript(45), meta(45), facets(45), // nothing is left
		facets(47), meta(47), // only its transcript is left
	} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, h.transcript(47), `{"type":"user","timestamp":"2026-01-10T08:00:00Z","cwd":"/work/moved","message":{"content":"Hi."}}`+"\n")
	// A copy somebody made of a facets file is no session.
	writeFile(t, filepath.Join(h.root, "weekly-facets", "0000002d copy.json"), `{"friction_counts":{"unverified_claim":1}}`)
	// It starts like session 41 and does not carry the label.
	clash := strings.Replace(sessionID(41), "-1111-", "-2222-", 1)
	clashFacets := filepath.Join(h.root, "weekly-facets", clash+".json")
	writeFile(t, clashFacets, `{"friction_counts":{"wrong_approach":1}}`)
	out, err := show("--project", h.project, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"2026-01-10  session " + sessionID(41) + "  in " + h.project + "\n   the extraction noted no detail\n",
		"date not recorded  session " + sessionID(43) + "\n",
		"2026-01-10  session " + sessionID(47) + "  in /work/moved\n   no facets left to read\n",
		"\n3 of 4 sessions named in the proposal shown; their facets count unverified_claim 2 times, the proposal 0.40 a session",
		"\nno transcript left to read for 3 of 4 sessions: 00000029, 0000002b, 0000002d\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "-2222-") || strings.Contains(out, "more than one session") {
		t.Errorf("a session without the label is shown:\n%s", out)
	}
	writeFile(t, clashFacets, `{"friction_counts":{"unverified_claim":1}}`)
	if out, err = show("--project", h.project, id); err != nil || !strings.Contains(out, clash) || !strings.Contains(out, "more than one session starts with 00000029") {
		t.Errorf("a clash that carries the label: %v\n%s", err, out)
	}
}

// TestCoachShowReadsTheRootOfTheCoach keeps the caches outside the default
// place, as coach --root does.
func TestCoachShowReadsTheRootOfTheCoach(t *testing.T) {
	h := risingFriction(t)
	h.facets(41, map[string]any{"friction_counts": map[string]int{"unverified_claim": 1}, "friction_detail": "Said it was done."})
	moved := filepath.Join(h.home, "usage")
	if err := os.Rename(h.root, moved); err != nil {
		t.Fatal(err)
	}
	h.root = moved
	id := byRule(h.coach(), coach.RuleFriction)[0].ID
	if out, err := show(id, "--root", moved); err != nil || !strings.Contains(out, "Said it was done.") || strings.Contains(out, "no facets left") {
		t.Errorf("%v\n%s", err, out)
	}
}

// TestCoachShowNeedsSessions strips the IDs, as a file from before they were
// saved.
func TestCoachShowNeedsSessions(t *testing.T) {
	h := risingFriction(t)
	p := byRule(h.coach(), coach.RuleFriction)[0]
	p.Evidence.SessionIDs = nil
	b, _ := json.Marshal(coach.Result{Proposals: []coach.Proposal{p}})
	file := filepath.Join(h.home, "old.json")
	writeFile(t, file, string(b))
	out, err := show(p.ID, "--proposals", file)
	if out != "" || err == nil || !strings.Contains(err.Error(), "names no session") || !strings.Contains(err.Error(), "run `weekly-insights coach` again") {
		t.Errorf("%v\n%s", err, out)
	}
}

// TestCoachShowRefusesAnUnknownFriction edits the change and its ID together.
func TestCoachShowRefusesAnUnknownFriction(t *testing.T) {
	h := risingFriction(t)
	p := byRule(h.coach(), coach.RuleFriction)[0]
	p.Change = "- Be good."
	sum := sha256.Sum256([]byte(p.Rule + "\x00" + p.Target + "\x00be good"))
	p.ID = hex.EncodeToString(sum[:6])
	b, _ := json.Marshal(coach.Result{Proposals: []coach.Proposal{p}})
	file := filepath.Join(h.home, "edited.json")
	writeFile(t, file, string(b))
	if out, err := show(p.ID, "--proposals", file); out != "" || err == nil || !strings.Contains(err.Error(), "matches no watched friction rate") {
		t.Errorf("%v\n%s", err, out)
	}
}

// TestCoachShowOpensDrafts drafts one fix for a hook that keeps blocking and
// one for a kind of friction, with a fake claude.
func TestCoachShowOpensDrafts(t *testing.T) {
	home, root, _ := demoFixture(t)
	fake, stdin, _, _ := demoFakes(t, `{"proposals":[
 {"gap":"friction:wrong_approach","title":"Confirm the approach first","change":"- State the approach in one line and wait for a yes."},
 {"gap":"failure:hook_blocked:guard.sh","title":"Respect the guard hook","change":"- When guard.sh blocks a command, read its message and change the command."}]}`)
	args := []string{"--root", root, "--days", "7", "--end", demoCurrent, "--claude", fake, "--draft"}
	if _, err := captureStdout(t, func() error { return cmdCoach(args) }); err != nil {
		t.Fatal(err)
	}
	// The same bytes as before the IDs were saved, so none of them is sent.
	golden(t, "learns-draft-stdin.txt", readFile(t, stdin))
	res, _, err := coach.LoadProposals(filepath.Join(home, "claude-weekly-insights"), "")
	if err != nil {
		t.Fatal(err)
	}
	drafts := map[string]coach.Proposal{}
	for _, p := range byRule(res, coach.RuleDrafted) {
		drafts[p.Metric.Kind] = p
	}
	hook, friction := drafts[coach.MetricFailure], drafts[coach.MetricFriction]
	if got := fmt.Sprint(hook.Evidence.SessionIDs, friction.Evidence.SessionIDs); got != "[a0000007 a0000008 a0000009] [a0000001 a0000002 a0000003 a0000004]" {
		t.Fatalf("sessions %s", got)
	}
	out, err := show(hook.ID)
	if err != nil || strings.Count(out, "Claude ran Bash:\n      sed -i s/a/b/ config.yaml\n") != 3 || !strings.Contains(out, "\n3 moments shown, 3 counted in the proposal\n") {
		t.Errorf("%v\n%s", err, out)
	}
	out, err = show(friction.ID)
	if err != nil || !slices.Equal(shownSessions(out), friction.Evidence.SessionIDs) || !strings.Contains(out, "count wrong_approach 4 times, the proposal 4 times\n") ||
		!strings.Contains(out, "Started a schema migration before agreeing the approach") {
		t.Errorf("%v\n%s", err, out)
	}

	if _, err := captureStdout(t, func() error { return cmdCoach([]string{"apply", "--write", hook.ID, friction.ID}) }); err != nil {
		t.Fatal(err)
	}
	if log := readFile(t, filepath.Join(home, "claude-weekly-insights", "coach", "applied.jsonl")); !strings.Contains(log, hook.ID) ||
		!strings.Contains(log, friction.ID) || strings.Contains(log, `"a0000007"`) || strings.Contains(log, "session_ids") {
		t.Errorf("applied.jsonl:\n%s", log)
	}
}

// TestProposalsFileNameIsPrintedSafely names a file with a terminal escape that
// is missing, that is not JSON, and that belongs to another project.
func TestProposalsFileNameIsPrintedSafely(t *testing.T) {
	h := newProjectHome(t)
	gone, bad, other := filepath.Join(h.home, "gone\x1b[2J.json"), filepath.Join(h.home, "bad\x1b[2J.json"), filepath.Join(h.home, "other\x1b[2J.json")
	writeFile(t, bad, "{")
	b, _ := json.Marshal(coach.Result{Project: "/work/\x1b[2J"})
	writeFile(t, other, string(b))
	for name, run := range map[string]func(...string) (string, error){"show": show,
		"apply": func(args ...string) (string, error) { return h.apply("apply", args...) }} {
		for file, args := range map[string][]string{gone: nil, bad: nil, other: {"--project", h.project}} {
			_, err := run(append(args, "x", "--proposals", file)...)
			if err == nil || !strings.Contains(err.Error(), `\033[2J.json`) || strings.Contains(err.Error(), "\x1b") {
				t.Errorf("%s %q: %q", name, file, err)
			}
		}
	}
	if _, _, err := coach.LoadProposals("", gone); !os.IsNotExist(err) {
		t.Errorf("a missing file is no longer known as one: %v", err)
	}
}
