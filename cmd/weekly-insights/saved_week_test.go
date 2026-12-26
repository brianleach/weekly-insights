package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// captureStderr returns what fn prints there.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	was := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = was }()
	fn()
	return readFile(t, f.Name())
}

// saveCmd runs aggregate or week for the week that ends on label. The week
// makes no model call.
func (h *projectHome) saveCmd(cmd, label string, extra ...string) (stderr string, err error) {
	h.t.Helper()
	args := append([]string{"--root", h.root, "--days", "7", "--end", label, "--include-scratch"}, extra...)
	run := cmdAggregate
	if cmd == "week" {
		run, args = cmdWeek, append(args, "--skip-insights", "--skip-extract")
	}
	stderr = captureStderr(h.t, func() { _, err = captureStdout(h.t, func() error { return run(args) }) })
	return stderr, err
}

func (h *projectHome) loseMetadata(from, to int) {
	h.t.Helper()
	for n := from; n <= to; n++ {
		if err := os.Remove(filepath.Join(h.root, "session-meta", sessionID(n)+".json")); err != nil {
			h.t.Fatal(err)
		}
	}
}

// quiet gives the sessions facets that hold no correction and no friction.
func (h *projectHome) quiet(from, to int) {
	h.t.Helper()
	for n := from; n <= to; n++ {
		h.facets(n, map[string]any{"session_id": sessionID(n), "underlying_goal": "fix", "goal_categories": map[string]int{"bug_fixing": 1},
			"outcome": "fully_achieved", "user_satisfaction_counts": map[string]int{"satisfied": 1}, "claude_helpfulness": "very_helpful",
			"session_type": "single_task", "friction_counts": map[string]int{}, "primary_success": "none", "brief_summary": "fixed"})
	}
}

// savedHome has ten sessions in the week that ended 2026-01-10, saved by
// aggregate: 6 failed calls in the first two and a correction in the third.
func savedHome(t *testing.T) (h *projectHome, week string) {
	t.Helper()
	h = newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.said(4, 10)
	h.quiet(3, 3)
	facets := filepath.Join(h.root, "weekly-facets", sessionID(3)+".json")
	writeFile(t, facets, strings.Replace(readFile(t, facets), "{", `{"user_corrections":["Use tabs."],`, 1))
	meta := filepath.Join(h.root, "session-meta", sessionID(4)+".json")
	writeFile(t, meta, strings.Replace(readFile(t, meta), "{", `{"tool_counts":{"Bash":4},`, 1))
	if _, err := h.saveCmd("aggregate", "2026-01-10"); err != nil {
		t.Fatal(err)
	}
	return h, filepath.Join(h.root, "weekly", "2026-01-10.json")
}

// TestSavedWeekIsKept: neither command saves a week over one that was counted
// from something that is gone, and neither writes anything else. With --replace
// both do, after they copied the old file.
func TestSavedWeekIsKept(t *testing.T) {
	for name, c := range map[string]struct {
		lose func(*projectHome)
		want string
	}{
		"every session":          {func(h *projectHome) { h.lose(1, 10, true) }, "10 of the 10 sessions saved for it are gone, transcript and metadata"},
		"four sessions":          {func(h *projectHome) { h.lose(7, 10, true) }, "4 of the 10 sessions saved for it are gone, transcript and metadata"},
		"two transcripts":        {func(h *projectHome) { h.lose(1, 2, false) }, "2 of its transcripts are gone, and failed calls saved for it may be in them"},
		"facets with a quote":    {func(h *projectHome) { h.loseFacets(3) }, "the facets of 1 of its sessions are gone, and what is saved from them would be lost"},
		"all of the metadata":    {func(h *projectHome) { h.timedAll(1, 10); h.loseMetadata(1, 10) }, "none of its sessions has metadata from /insights any more"},
		"a file nobody can read": {func(h *projectHome) { writeFile(h.t, filepath.Join(h.root, "weekly", "2026-01-10.json"), "{") }, "what it holds is not known, "},
	} {
		for _, cmd := range []string{"aggregate", "week"} {
			t.Run(cmd+" "+name, func(t *testing.T) {
				h, week := savedHome(t)
				c.lose(h)
				before, files := readFile(t, week), lstree(t, h.home)
				_, err := h.saveCmd(cmd, "2026-01-10")
				if err == nil || !strings.Contains(err.Error(), "the saved week 2026-01-10 was kept and nothing was written: "+c.want) ||
					!strings.HasSuffix(err.Error(), "; to save it anyway add --replace, which copies the old file first") {
					t.Fatalf("got %v", err)
				}
				if readFile(t, week) != before || lstree(t, h.home) != files {
					t.Fatal("a refusal wrote something")
				}
				if out, err := h.saveCmd("aggregate", "2026-01-10", "--no-save"); err != nil || lstree(t, h.home) != files {
					t.Errorf("--no-save: %s%v", out, err)
				}

				stderr, err := h.saveCmd(cmd, "2026-01-10", "--replace")
				if copied := week + ".before-replace"; err != nil || readFile(t, copied) != before || !strings.Contains(stderr, "the week saved before is kept as "+copied+"\n") {
					t.Fatalf("--replace: %v\n%s", err, stderr)
				}
				second := readFile(t, week)
				if second == before {
					t.Fatal("--replace saved nothing")
				}
				if stderr, err = h.saveCmd(cmd, "2026-01-10", "--replace"); err != nil || !strings.Contains(stderr, week+".before-replace-2\n") ||
					readFile(t, week+".before-replace") != before || readFile(t, week+".before-replace-2") != second {
					t.Errorf("--replace again: %v\n%s", err, stderr)
				}
				if snaps, err := snapshot.List(h.paths()); err != nil || len(snaps) != 1 {
					t.Errorf("the copies are read as weeks: %d, %v", len(snaps), err)
				}
			})
		}
	}
}

// timedAll gives the sessions transcripts that hold their times.
func (h *projectHome) timedAll(from, to int) {
	h.t.Helper()
	for n := from; n <= to; n++ {
		h.timed(n)
	}
}

// TestReplaceNeedsItsCopy: when the old week cannot be copied it stays.
func TestReplaceNeedsItsCopy(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads any file")
	}
	h, week := savedHome(t)
	before := readFile(t, week)
	if err := os.Chmod(week, 0o200); err != nil {
		t.Fatal(err)
	}
	_, err := h.saveCmd("aggregate", "2026-01-10", "--replace")
	if err == nil || !strings.Contains(err.Error(), "the saved week was kept, since it could not be copied: ") {
		t.Errorf("got %v", err)
	}
	if err := os.Chmod(week, 0o600); err != nil {
		t.Fatal(err)
	}
	if readFile(t, week) != before {
		t.Error("the saved week changed")
	}
}

// TestReplaceWithNothingSaved copies nothing and says nothing of a copy.
func TestReplaceWithNothingSaved(t *testing.T) {
	h, _ := savedHome(t)
	stderr, err := h.saveCmd("aggregate", "2026-01-17", "--replace")
	if err != nil || strings.Contains(stderr, "kept as") {
		t.Errorf("%v\n%s", err, stderr)
	}
}

// TestNewWeekIsSavedAfterAnOldOneStays: what week refuses for an old week holds
// for that week only, and the old bundle stays with the old week.
func TestNewWeekIsSavedAfterAnOldOneStays(t *testing.T) {
	h, old := savedHome(t)
	if _, err := h.saveCmd("week", "2026-01-10"); err != nil {
		t.Fatal(err)
	}
	h.lose(1, 10, true)
	h.week(h.project, afterWeek, 10, 1)
	before, bundle := readFile(t, old), lstree(t, h.reports())
	if _, err := h.saveCmd("week", "2026-01-10"); err == nil {
		t.Error("the old week was saved again")
	}
	if lstree(t, h.reports()) != bundle {
		t.Error("the old bundle changed")
	}
	if stderr, err := h.saveCmd("week", "2026-01-24"); err != nil {
		t.Errorf("the new week: %v\n%s", err, stderr)
	}
	saved, err := snapshot.LoadWindow(h.paths(), "2026-01-24", 7)
	if err != nil || saved.Sessions.Substantive != 10 || saved.Failures.Total != 3 {
		t.Errorf("the new week is %+v, %v", saved.Sessions, err)
	}
	if readFile(t, old) != before {
		t.Error("the old week changed")
	}
}

// TestSavedWeekAndTheConfig: a session the week was not counted from is not
// missed, and one it was counted from is, whatever the config leaves out now.
func TestSavedWeekAndTheConfig(t *testing.T) {
	other := store.Config{ExcludeProjectGlobs: []string{"*/other"}}
	for name, c := range map[string]struct {
		then, now store.Config
		noProject bool // for the session that is lost, else it is work/other
		kept      bool
	}{
		"left out both times": {other, other, false, false},
		"left out then":       {other, store.Config{}, false, false},
		"left out now":        {store.Config{}, other, false, true},
		"counted both times":  {store.Config{}, store.Config{}, false, true},
		"of no project":       {other, other, true, true},
	} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 3, 1)
		project := filepath.Join(h.home, "work", "other")
		if c.noProject {
			project = ""
		}
		h.add(project, baseWeek, nil, missingPath)
		o := window.Options{Days: 7, End: time.Date(2026, 1, 10, 23, 59, 59, 0, time.UTC), Config: c.then}
		if _, _, err := weekAggregate(h.paths(), o, false); err != nil {
			t.Fatal(err)
		}
		h.lose(4, 4, false)
		o.Config = c.now
		if _, _, err := weekAggregate(h.paths(), o, false); (err != nil) != c.kept {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// inventedWeek is one week on disk, made from a seed.
type inventedWeek struct {
	t        *testing.T
	rng      *rand.Rand
	p        store.Paths
	sessions []*inventedSession
}

type inventedSession struct {
	id, project      string
	start            time.Time
	metadata, counts bool // counts: tool calls, which only metadata gives
	short            bool
	failed           int
	facets, quote    string // where the facets are from, and what they hold
}

func (w *inventedWeek) add(from, to time.Time) {
	r := w.rng
	s := &inventedSession{id: fmt.Sprintf("%08x-1111-4111-8111-111111111111", len(w.sessions)+1),
		project:  []string{"/work/a", "/work/a", "/work/b", "/scratch/x"}[r.Intn(4)],
		start:    from.Add(time.Duration(r.Int63n(int64(to.Sub(from))))).Truncate(time.Second),
		metadata: r.Intn(5) > 0, counts: r.Intn(2) == 0, short: r.Intn(6) == 0, failed: r.Intn(3)}
	w.sessions = append(w.sessions, s)
	w.facets(s)
	w.write(s)
}

func (w *inventedWeek) facets(s *inventedSession) {
	s.facets = []string{"", "facets", "weekly-facets", "weekly-facets"}[w.rng.Intn(4)]
	switch s.facets {
	case "facets": // those of /insights hold no corrections
		s.quote = []string{"", "friction_detail"}[w.rng.Intn(2)]
	case "weekly-facets":
		s.quote = []string{"", "friction_detail", "user_corrections"}[w.rng.Intn(3)]
	}
}

func (w *inventedWeek) file(s *inventedSession, dir string) string {
	if dir == "projects" {
		return filepath.Join(w.p.ClaudeHome, "projects", "-work", s.id+".jsonl")
	}
	return filepath.Join(w.p.Root, dir, s.id+".json")
}

func (w *inventedWeek) write(s *inventedSession) {
	n := map[bool]int{false: 6, true: 1}[s.short]
	if s.metadata {
		tools := ""
		if s.counts {
			tools = `,"tool_counts":{"Bash":3}`
		}
		writeFile(w.t, w.file(s, "session-meta"), fmt.Sprintf(`{"session_id":%q,"project_path":%q,"start_time":%q,"duration_minutes":30,"user_message_count":%d%s}`,
			s.id, s.project, s.start.Format(time.RFC3339), n, tools))
	}
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"type":"user","cwd":%q,"timestamp":%q,"message":{"content":"Build it."}}`+"\n", s.project, s.start.Add(time.Duration(5*i)*time.Minute).Format(time.RFC3339))
	}
	for i := range s.failed {
		fmt.Fprintf(&b, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t%d","name":"Bash","input":{"command":"ls missing"}}]}}`+"\n", i)
		fmt.Fprintf(&b, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t%d","is_error":true,"content":"ls: missing: No such file or directory"}]}}`+"\n", i)
	}
	writeFile(w.t, w.file(s, "projects"), b.String())
	if s.facets != "" {
		f := map[string]any{"session_id": s.id, "outcome": "fully_achieved"}
		switch s.quote {
		case "friction_detail":
			f[s.quote] = "It guessed."
		case "user_corrections":
			f[s.quote] = []string{"Use tabs."}
		}
		j, _ := json.Marshal(f)
		writeFile(w.t, w.file(s, s.facets), string(j))
	}
}

func (w *inventedWeek) remove(s *inventedSession, dirs ...string) {
	for _, d := range dirs {
		if err := os.Remove(w.file(s, d)); err != nil && !os.IsNotExist(err) {
			w.t.Fatal(err)
		}
	}
}

// grow is what a normal week does after it was saved.
func (w *inventedWeek) grow(from, to time.Time) {
	for range w.rng.Intn(3) {
		w.add(from, to)
	}
	for _, s := range w.sessions {
		switch w.rng.Intn(8) {
		case 0: // it goes on
			s.failed += 2
			s.short = false
		case 1: // /insights wrote its metadata
			s.metadata = true
		case 2: // its facets were extracted
			if s.facets == "" {
				w.facets(s)
			}
		}
		w.write(s)
	}
}

// lose takes away one thing the saved week was counted from. It says which, or
// "" when this week holds no such thing.
func (w *inventedWeek) lose(saved snapshot.Snapshot) string {
	var counted []*inventedSession
	for _, s := range w.sessions {
		at, _ := time.Parse(time.RFC3339, saved.GeneratedAt)
		start, _ := time.Parse(time.RFC3339, saved.Window.Start)
		if !s.short && s.project != "/scratch/x" && !s.start.After(at) && !s.start.Before(start) {
			counted = append(counted, s)
		}
	}
	if len(counted) == 0 {
		return ""
	}
	s := counted[w.rng.Intn(len(counted))]
	switch w.rng.Intn(4) {
	case 0:
		w.remove(s, "projects", "session-meta", "facets", "weekly-facets")
		return "a session"
	case 1:
		if s.metadata && saved.Failures.Total > 0 {
			w.remove(s, "projects")
			return "a transcript"
		}
	case 2:
		if s.quote != "" {
			w.remove(s, "facets", "weekly-facets")
			return "facets"
		}
	case 3:
		if len(saved.Tools) > 0 {
			for _, s := range w.sessions {
				w.remove(s, "session-meta")
			}
			return "the metadata"
		}
	}
	return ""
}

// TestThousandInventedWeeks: a week that was never saved, one that grew and one
// that is saved again as it is are all saved. After a loss the week stays, byte
// for byte.
func TestThousandInventedWeeks(t *testing.T) {
	cfg := store.Config{ExcludeProjectGlobs: []string{"/scratch/*"}}
	dir := t.TempDir()
	lost := map[string]int{}
	for seed := range 1000 {
		home := filepath.Join(dir, fmt.Sprint(seed))
		w := &inventedWeek{t: t, rng: rand.New(rand.NewSource(int64(seed))), p: store.Paths{Root: filepath.Join(home, "usage-data"), ClaudeHome: home}}
		for _, d := range []string{"usage-data/session-meta", "usage-data/facets", "usage-data/weekly-facets", "projects/-work"} {
			if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		week := filepath.Join(w.p.Snapshots(), "2026-01-10.json")
		save := func(at time.Time) error {
			_, _, err := weekAggregate(w.p, window.Options{Days: 7, End: at, Config: cfg}, false)
			return err
		}
		// The clock of a save is the real one. This makes it one of that time.
		savedAt := func(at time.Time) snapshot.Snapshot {
			s, err := snapshot.LoadWindow(w.p, "2026-01-10", 7)
			if err != nil {
				t.Fatal(err)
			}
			s.GeneratedAt = at.Format(time.RFC3339)
			if _, err := snapshot.Save(w.p, s); err != nil {
				t.Fatal(err)
			}
			return s
		}

		over := time.Date(2026, 1, 10, 23, 59, 59, 0, time.UTC)
		first := over
		if w.rng.Intn(2) == 0 {
			first = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC) // --end left out, at noon
		}
		for range 1 + w.rng.Intn(5) {
			w.add(first.AddDate(0, 0, -7), first)
		}
		if err := save(first); err != nil {
			t.Fatalf("seed %d, never saved: %v", seed, err)
		}
		savedAt(first)
		if err := save(first); err != nil {
			t.Fatalf("seed %d, as it is: %v", seed, err)
		}
		savedAt(first)
		from := first.Add(time.Minute)
		if first == over {
			from = over.AddDate(0, 0, -7) // a session that is found late
		}
		w.grow(from, over)
		if err := save(over); err != nil {
			t.Fatalf("seed %d, grown: %v", seed, err)
		}
		saved := savedAt(over)
		before := readFile(t, week)
		if what := w.lose(saved); what != "" {
			lost[what]++
			if err := save(over); err == nil || !strings.Contains(err.Error(), "the saved week 2026-01-10 was kept") {
				t.Fatalf("seed %d, %s gone: %v", seed, what, err)
			}
			if readFile(t, week) != before {
				t.Fatalf("seed %d, %s gone: the saved week changed", seed, what)
			}
		}
		if err := os.RemoveAll(home); err != nil {
			t.Fatal(err)
		}
	}
	for _, what := range []string{"a session", "a transcript", "facets", "the metadata"} {
		if lost[what] < 50 {
			t.Errorf("%s was lost in %d weeks only", what, lost[what])
		}
	}
	t.Logf("lost: %v", lost)
}

// TestCorrectionFixNeedsWholeWeeks: a correction fix proposed from half a week
// is not judged until both weeks have all their facets, the command that fills
// them is printed, and the verdict is then on the whole count.
func TestCorrectionFixNeedsWholeWeeks(t *testing.T) {
	for _, global := range []bool{true, false} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 0)
		h.week(h.project, afterWeek, 10, 0)
		h.said(1, 20)
		h.corrections(1, 3, "Use tabs.")
		h.quiet(4, 5)
		h.aggregate("2026-01-10")
		var scope []string
		project := ""
		if !global {
			project, scope = h.project, []string{"--project", h.project}
		}
		h.applyRule(coach.RuleCorrection, time.Date(2026, 1, 12, 9, 0, 0, 0, time.UTC), scope...)
		h.corrections(11, 17, "Use tabs.")
		h.aggregate("2026-01-24")

		check := func(outcome, reason, next string) {
			t.Helper()
			v := h.checkScope(project, projectNow)
			got := facetCommands(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, project, []coach.Verdict{v, v}, projectNow)
			if v.Outcome != outcome || v.Reason != reason || got != next {
				t.Errorf("global %t: %s (%s)\n%s", global, v.Outcome, v.Reason, got)
			}
		}
		fill := func(label string) string {
			days := " --days 7 --end '" + label + "'"
			out := "unmeasurable, facets are missing; to fill them: weekly-insights extract --all" + days
			if global {
				out += " && weekly-insights aggregate --quiet" + days
			}
			return out + "\n"
		}
		check(coach.OutcomeUnmeasurable, "window 2026-01-10: 5 of 10 facets read", fill("2026-01-10"))
		h.corrections(6, 9, "Use tabs.")
		h.quiet(10, 10)
		h.aggregate("2026-01-10")
		check(coach.OutcomeUnmeasurable, "window 2026-01-24: 7 of 10 facets read", fill("2026-01-24"))
		h.quiet(18, 20)
		h.aggregate("2026-01-24")
		// Three were seen when the fix was proposed: that would be regressed.
		check(coach.OutcomeHolding, "7 to 7, within the noise floor", "")
	}
}

// TestCorrectionFixThatCannotBeFilled: a missing baseline has no other date, a
// missing week after it has.
func TestCorrectionFixThatCannotBeFilled(t *testing.T) {
	for name, c := range map[string]struct {
		missing int // the session without facets or a transcript
		global  bool
		want    string
	}{
		"baseline, global":  {10, true, "; it is the week the fix was proposed from, so the fix cannot be judged\n"},
		"baseline, project": {10, false, "; it is the week the fix was proposed from, so the fix cannot be judged\n"},
		"later, global":     {20, true, "; save one under another date: weekly-insights week --all --end DAY\n"},
		"later, project":    {20, false, "; the next whole week is judged on its own\n"},
	} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 0)
		h.week(h.project, afterWeek, 10, 0)
		h.said(1, 20)
		h.corrections(1, 3, "Use tabs.")
		for n := 4; n <= 20; n++ {
			if n != c.missing {
				h.quiet(n, n)
			}
		}
		h.aggregate("2026-01-10", "2026-01-24")
		project, scope := "", []string(nil)
		if !c.global {
			project, scope = h.project, []string{"--project", h.project}
		}
		h.applyRule(coach.RuleCorrection, time.Date(2026, 1, 12, 9, 0, 0, 0, time.UTC), scope...)
		h.lose(c.missing, c.missing, false)
		v := h.checkScope(project, projectNow)
		got := facetCommands(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, project, []coach.Verdict{v}, projectNow)
		if v.Outcome != coach.OutcomeUnmeasurable || !strings.HasSuffix(got, "facets cannot be made for 1 of its sessions, since the transcript is gone or empty"+c.want) {
			t.Errorf("%s: %+v\n%s", name, v, got)
		}
	}
}

// TestCoachCheckPrintsTheFillCommandOfAFix follows the printed command to the
// week it saves, for a fix that is judged on windows of ten days.
func TestCoachCheckPrintsTheFillCommandOfAFix(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 9, 0)
	h.add(h.project, baseWeek.AddDate(0, 0, -6), nil) // in the ten days, not in the last seven
	h.week(h.project, afterWeek, 10, 0)
	h.said(1, 20)
	h.corrections(1, 3, "Use tabs.")
	h.quiet(4, 9)
	h.quiet(11, 20)
	save := func(label string) snapshot.Snapshot {
		end, _ := time.Parse("2006-01-02", label)
		s, _, err := weekAggregate(h.paths(), window.Options{Days: 10, End: end.Add(24*time.Hour - time.Second), IncludeScratch: true}, false)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	base := save("2026-01-10")
	save("2026-01-24")
	ps := byRule(coach.Propose(coach.Input{Current: base}), coach.RuleCorrection)
	if len(ps) != 1 {
		t.Fatalf("proposals %+v", ps)
	}
	if _, err := coach.Apply(ps, coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Label: "2026-01-10", Days: 10, Write: true,
		Now: time.Date(2026, 1, 12, 9, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	out, err := h.checkCmd()
	files := " --config " + coach.ShellQuote(filepath.Join(h.home, "config.json")) + " --root " + coach.ShellQuote(h.root)
	days := " --days 10 --end '2026-01-10'" + files
	want := "unmeasurable, facets are missing; to fill them: weekly-insights extract --all" + days + " && weekly-insights aggregate --quiet" + days + "\n"
	if err != nil || strings.Count(out, want) != 1 {
		t.Fatalf("%s%v\nwant %s", out, err, want)
	}
	transcript := readFile(t, h.transcript(10))
	h.lose(10, 10, false)
	if out, err := h.checkCmd(); err != nil || !strings.Contains(out, "facets cannot be made for 1 of its sessions") {
		t.Errorf("no transcript: %s%v", out, err)
	}
	writeFile(t, h.transcript(10), transcript)
	h.quiet(10, 10)
	if err := cmdAggregate([]string{"--quiet", "--days", "10", "--end", "2026-01-10", "--config", filepath.Join(h.home, "config.json"), "--root", h.root}); err != nil {
		t.Fatal(err)
	}
	var again bytes.Buffer
	if err := cmdCoachCheck(&again, []string{"--root", h.root, "--config", filepath.Join(h.home, "config.json"), "--claude-dir", h.claude}); err != nil ||
		!strings.Contains(again.String(), "3 to 0") {
		t.Errorf("%s%v", again.String(), err)
	}
}
