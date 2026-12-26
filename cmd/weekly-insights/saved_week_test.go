package main

import (
	"bytes"
	"encoding/json"
	"errors"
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
// aggregate: 6 failed calls in the first two, a correction in the third and
// facets without one in the fifth.
func savedHome(t *testing.T) (h *projectHome, week string) {
	t.Helper()
	h = newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.said(4, 10)
	h.quiet(3, 3)
	h.quiet(5, 5)
	facets := filepath.Join(h.root, "weekly-facets", sessionID(3)+".json")
	writeFile(t, facets, strings.Replace(readFile(t, facets), "{", `{"user_corrections":["Use tabs."],`, 1))
	meta := filepath.Join(h.root, "session-meta", sessionID(4)+".json")
	writeFile(t, meta, strings.Replace(readFile(t, meta), "{", `{"tool_counts":{"Bash":4},`, 1))
	week = filepath.Join(h.root, "weekly", "2026-01-10.json")
	if err := os.Remove(week); err != nil { // the one every projectHome has
		t.Fatal(err)
	}
	if _, err := h.saveCmd("aggregate", "2026-01-10"); err != nil {
		t.Fatal(err)
	}
	return h, week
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
		"facets without a quote": {func(h *projectHome) { h.loseFacets(5) }, "the facets of 1 of its sessions are gone, and what is saved from them would be lost"},
		"all of the metadata":    {func(h *projectHome) { h.timedAll(1, 10); h.loseMetadata(1, 10) }, "the metadata from /insights of 10 of its sessions is gone, and "},
		"some of the metadata":   {func(h *projectHome) { h.timedAll(1, 10); h.loseMetadata(2, 10) }, "the metadata from /insights of 9 of its sessions is gone, and "},
		"one session, and another is found late": {func(h *projectHome) {
			h.lose(8, 8, true)
			h.add(h.project, baseWeek, nil)
		}, "1 of the 10 sessions saved for it are gone, transcript and metadata"},
		"a file nobody can read": {func(h *projectHome) { writeFile(h.t, filepath.Join(h.root, "weekly", "2026-01-10.json"), "{") }, "what it holds is not known, "},
	} {
		for _, cmd := range []string{"aggregate", "week"} {
			t.Run(cmd+" "+name, func(t *testing.T) {
				h, week := savedHome(t)
				c.lose(h)
				before, files := readFile(t, week), lstree(t, h.home)
				_, err := h.saveCmd(cmd, "2026-01-10")
				if err == nil || !strings.Contains(err.Error(), "the saved week 2026-01-10 was kept and nothing was written: "+c.want) ||
					!strings.HasSuffix(err.Error(), "; to save it anyway add --replace once, which copies the old file first and clears this") {
					t.Fatalf("got %v", err)
				}
				if readFile(t, week) != before || lstree(t, h.home) != files {
					t.Fatal("a refusal wrote something")
				}
				if out, err := h.saveCmd("aggregate", "2026-01-10", "--no-save"); err != nil || lstree(t, h.home) != files {
					t.Errorf("--no-save: %s%v", out, err)
				}

				stderr, err := h.saveCmd(cmd, "2026-01-10", "--replace")
				if copied := week + ".before-replace"; err != nil || readFile(t, copied) != before || !strings.HasPrefix(stderr, "the week saved before is kept as "+copied+"\n") {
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

// TestMetadataComesBack: a week stays until the metadata of its last session is
// there again, and one short session with metadata makes up for none.
func TestMetadataComesBack(t *testing.T) {
	h, week := savedHome(t)
	h.timedAll(1, 10)
	h.add(h.project, baseWeek, nil)
	h.messages(11, 1)
	if _, err := h.saveCmd("aggregate", "2026-01-10"); err != nil {
		t.Fatal(err)
	}
	before, files := readFile(t, week), map[int]string{}
	meta := func(n int) string { return filepath.Join(h.root, "session-meta", sessionID(n)+".json") }
	for n := 1; n <= 10; n++ {
		files[n] = readFile(t, meta(n))
	}
	h.loseMetadata(1, 10)
	for n := 1; n <= 10; n++ {
		_, err := h.saveCmd("aggregate", "2026-01-10")
		if want := fmt.Sprintf("the metadata from /insights of %d of its sessions is gone", 11-n); err == nil || !strings.Contains(err.Error(), want) || readFile(t, week) != before {
			t.Fatalf("%d back: %v", n-1, err)
		}
		writeFile(t, meta(n), files[n])
	}
	if stderr, err := h.saveCmd("aggregate", "2026-01-10"); err != nil {
		t.Errorf("all back: %v\n%s", err, stderr)
	}
}

// TestSameGapsAreSavedAgain: what was not there when a week was first saved is
// not missed later, and leaves no copies.
func TestSameGapsAreSavedAgain(t *testing.T) {
	h, week := savedHome(t)
	h.lose(1, 1, false)
	h.timed(8)
	h.loseMetadata(8, 8)
	h.loseFacets(5)
	if _, err := h.saveCmd("aggregate", "2026-01-10", "--replace"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if stderr, err := h.saveCmd("aggregate", "2026-01-10"); err != nil || strings.Contains(stderr, "kept as") {
			t.Fatalf("%v\n%s", err, stderr)
		}
	}
	if copies, _ := filepath.Glob(week + ".*"); len(copies) != 1 {
		t.Errorf("copies %q", copies)
	}
	h.lose(2, 2, false)
	if _, err := h.saveCmd("aggregate", "2026-01-10"); err == nil || !strings.Contains(err.Error(), "1 of its transcripts are gone") {
		t.Errorf("one more gone: %v", err)
	}
}

// older makes the file of a saved week one of a version that did not note what
// it was counted from.
func (h *projectHome) older(week string) {
	h.t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(h.t, week)), &m); err != nil || m["sources"] == nil {
		h.t.Fatalf("%v, sources %v", err, m["sources"])
	}
	delete(m, "sources")
	b, _ := json.Marshal(m)
	writeFile(h.t, week, string(b))
}

// TestWeekOfAnOlderVersion: it is refused when a loss is seen, and otherwise
// replaced only after a word and a copy. After that it is a week like any other.
func TestWeekOfAnOlderVersion(t *testing.T) {
	for name, c := range map[string]struct {
		lose func(*projectHome)
		kept string
	}{
		"as it was":              {func(*projectHome) {}, ""},
		"some metadata gone":     {func(h *projectHome) { h.timedAll(1, 10); h.loseMetadata(1, 9) }, ""},
		"all of the metadata":    {func(h *projectHome) { h.timedAll(1, 10); h.loseMetadata(1, 10) }, "none of its sessions has metadata from /insights any more"},
		"a session":              {func(h *projectHome) { h.lose(8, 8, true) }, "1 of the 10 sessions saved for it are gone"},
		"facets without a quote": {func(h *projectHome) { h.loseFacets(5) }, "the facets of 1 of its sessions are gone"},
		"facets with a quote":    {func(h *projectHome) { h.loseFacets(3); h.quiet(9, 9) }, "the facets of 1 of its sessions are gone"},
		"a transcript":           {func(h *projectHome) { h.lose(1, 1, false) }, "1 of its transcripts are gone, and failed calls saved for it may be in them (the week is from an older version, which did not note whether they were there when it was saved); to save it anyway add --replace once, "},
	} {
		for _, cmd := range []string{"aggregate", "week"} {
			h, week := savedHome(t)
			h.older(week)
			c.lose(h)
			before := readFile(t, week)
			stderr, err := h.saveCmd(cmd, "2026-01-10")
			copies, _ := filepath.Glob(week + ".*")
			if c.kept != "" {
				if err == nil || !strings.Contains(err.Error(), c.kept) || readFile(t, week) != before || len(copies) != 0 {
					t.Errorf("%s %s: %v, copies %q", cmd, name, err, copies)
				}
				continue
			}
			if err != nil || len(copies) != 1 || readFile(t, copies[0]) != before || readFile(t, week) == before ||
				!strings.Contains(stderr, "is from an older version, which did not note what it was counted from") || !strings.Contains(stderr, "kept as "+copies[0]+"\n") {
				t.Fatalf("%s %s: %v, copies %q\n%s", cmd, name, err, copies, stderr)
			}
			stderr, err = h.saveCmd(cmd, "2026-01-10")
			if again, _ := filepath.Glob(week + ".*"); err != nil || len(again) != 1 || strings.Contains(stderr, "older version") {
				t.Errorf("%s %s, once more: %v, copies %q\n%s", cmd, name, err, again, stderr)
			}
		}
	}
}

// TestOneReplaceClearsAnOlderWeek: a transcript was missing from the start, and
// the older version did not note that.
func TestOneReplaceClearsAnOlderWeek(t *testing.T) {
	h, week := savedHome(t)
	h.lose(1, 1, false)
	h.older(week)
	for i, c := range []struct {
		flag []string
		kept bool
	}{{nil, true}, {nil, true}, {[]string{"--replace"}, false}, {nil, false}, {nil, false}} {
		if stderr, err := h.saveCmd("aggregate", "2026-01-10", c.flag...); (err != nil) != c.kept {
			t.Errorf("run %d: %v\n%s", i, err, stderr)
		}
	}
	if copies, _ := filepath.Glob(week + ".*"); len(copies) != 1 {
		t.Errorf("copies %q", copies)
	}
}

// agent adds a session of an agent. The IDs of those share their first
// characters.
func (h *projectHome) agent(id string, start time.Time, facets bool) (files []string) {
	h.t.Helper()
	meta := filepath.Join(h.root, "session-meta", id+".json")
	writeFile(h.t, meta, fmt.Sprintf(`{"session_id":%q,"project_path":%q,"start_time":%q,"duration_minutes":30,"user_message_count":10}`, id, h.project, start.Format(time.RFC3339)))
	transcript := filepath.Join(h.claude, "projects", "-work", id+".jsonl")
	writeFile(h.t, transcript, `{"type":"user","message":{"content":"Build it."}}`+"\n")
	files = []string{meta, transcript}
	if facets {
		f := filepath.Join(h.root, "weekly-facets", id+".json")
		writeFile(h.t, f, `{"outcome":"fully_achieved"}`)
		files = append(files, f)
	}
	return files
}

// TestSessionsThatStartAlike: two sessions with the same first characters in
// their IDs are two sessions.
func TestSessionsThatStartAlike(t *testing.T) {
	t.Run("one of them gone", func(t *testing.T) {
		h, week := savedHome(t)
		h.agent("agent-aaaa1111", baseWeek, false)
		files := h.agent("agent-aaaa2222", baseWeek, false)
		if _, err := h.saveCmd("aggregate", "2026-01-10"); err != nil {
			t.Fatal(err)
		}
		before := readFile(t, week)
		for _, f := range files {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.saveCmd("aggregate", "2026-01-10"); err == nil || !strings.Contains(err.Error(), "1 of the 12 sessions saved for it are gone") || readFile(t, week) != before {
			t.Errorf("got %v", err)
		}
	})
	t.Run("both there", func(t *testing.T) {
		h, _ := savedHome(t)
		// By name the first, by time the last.
		h.agent("agent-aaaa1111", baseWeek.Add(time.Hour), true)
		h.agent("agent-aaaa2222", baseWeek, false)
		for i := range 3 {
			if _, err := h.saveCmd("aggregate", "2026-01-10"); err != nil {
				t.Fatalf("save %d: %v", i, err)
			}
		}
	})
}

// TestCutOffCopiesAreRemoved: only what copySaved names so, only after a day,
// and only when a week is saved.
func TestCutOffCopiesAreRemoved(t *testing.T) {
	h, week := savedHome(t)
	dir := filepath.Dir(week)
	day := 24 * time.Hour
	files := map[string]struct {
		age  time.Duration
		gone bool
	}{
		".2026-01-10.json.copy-123":       {day + time.Minute, true},
		".2025-12-27.json.copy-9":         {30 * day, true}, // of another week
		".2026-01-10-10d.json.copy-4":     {2 * day, true},
		".2026-01-10.json.copy-124":       {day - time.Minute, false},
		".2026-01-10.json.copy-":          {2 * day, false},
		".2026-01-10.json.copy-12a":       {2 * day, false},
		".2026-01-10.json.copy-12.json":   {2 * day, false},
		".notes.json.copy-12":             {2 * day, false},
		"2026-01-10.json.copy-12":         {2 * day, false},
		"x.2026-01-10.json.copy-12":       {2 * day, false},
		"2026-01-10.json.before-replace":  {2 * day, false},
		".2026-01-10.json.before-replace": {2 * day, false},
	}
	for name, f := range files {
		writeFile(t, filepath.Join(dir, name), "{")
		at := time.Now().Add(-f.age)
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	folder := filepath.Join(dir, ".2026-01-10.json.copy-77")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * day)
	if err := os.Chtimes(folder, old, old); err != nil {
		t.Fatal(err)
	}
	there := func(name string) bool {
		_, err := os.Lstat(filepath.Join(dir, name))
		return err == nil
	}
	h.lose(1, 1, false)
	if _, err := h.saveCmd("aggregate", "2026-01-10"); err == nil {
		t.Fatal("saved")
	}
	for name := range files {
		if !there(name) {
			t.Errorf("%s is gone after a refusal", name)
		}
	}
	if _, err := h.saveCmd("aggregate", "2026-01-17"); err != nil {
		t.Fatal(err)
	}
	for name, f := range files {
		if there(name) == f.gone {
			t.Errorf("%s: still there %t", name, there(name))
		}
	}
	if !there(filepath.Base(folder)) {
		t.Error("a directory was removed")
	}
}

// TestSourcesAreShownNowhere: what a week was counted from is in its file and in
// the JSON of aggregate, and in no page, bundle, table or other output.
func TestSourcesAreShownNowhere(t *testing.T) {
	h, week := savedHome(t)
	h.week(h.project, afterWeek, 10, 1)
	if _, err := h.saveCmd("aggregate", "2026-01-24"); err != nil {
		t.Fatal(err)
	}
	// Names that are nowhere else on disk.
	const mark = "sourcemark"
	for _, label := range []string{"2026-01-10", "2026-01-24"} {
		path := filepath.Join(filepath.Dir(week), label+".json")
		var s snapshot.Snapshot
		if err := json.Unmarshal([]byte(readFile(t, path)), &s); err != nil {
			t.Fatal(err)
		}
		s.Sources[mark] = snapshot.Source{Counted: true, Facets: mark}
		if _, err := snapshot.Save(h.paths(), s); err != nil {
			t.Fatal(err)
		}
	}
	shown := func(what, text string) {
		t.Helper()
		for _, s := range []string{mark, `"sources"`, "&#34;sources&#34;", "&quot;sources&quot;", sessionID(1), sessionID(12)} {
			if strings.Contains(text, s) {
				t.Errorf("%s shows %q", what, s)
			}
		}
	}
	root := []string{"--root", h.root}
	pages := filepath.Join(t.TempDir(), "pages")
	for name, run := range map[string]func() error{
		"report":         func() error { return cmdReport(root) },
		"report --trend": func() error { return cmdReport(append(root, "--trend")) },
		"report --html":  func() error { return cmdReport(append(root, "--html", "--out", pages)) },
		"coach":          func() error { return cmdCoach(h.args()) },
		"coach --json":   func() error { return cmdCoach(h.args("--json")) },
		"coach check":    func() error { return cmdCoachCheck(os.Stdout, append(root, "--claude-dir", h.claude)) },
	} {
		var out string
		var err error
		stderr := captureStderr(t, func() { out, err = captureStdout(t, run) })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		shown(name, out+stderr)
	}
	// The bundle of a week whose trend and comparison read both.
	stderr, err := h.saveCmd("week", "2026-01-31")
	if err != nil {
		t.Fatal(err)
	}
	shown("week", stderr)
	read := 0
	for _, dir := range []string{pages, h.reports()} {
		if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			read++
			shown(path, readFile(t, path))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if read < 10 {
		t.Errorf("only %d files were read", read)
	}
	out, err := captureStdout(t, func() error {
		return cmdAggregate(append(root, "--days", "7", "--end", "2026-01-24", "--include-scratch", "--no-save"))
	})
	if err != nil || !strings.Contains(out, `"sources"`) || !strings.Contains(out, sessionID(12)) {
		t.Errorf("the JSON of aggregate has no sources: %v", err)
	}
}

// TestCopyIsWholeWhenItHasItsName watches the name of the copy while a large
// week is copied. A kill at any moment leaves what is seen here.
func TestCopyIsWholeWhenItHasItsName(t *testing.T) {
	h, week := savedHome(t)
	writeFile(t, week, readFile(t, week)+strings.Repeat(" ", 64<<20))
	fi, err := os.Stat(week)
	if err != nil {
		t.Fatal(err)
	}
	seen, stop := make(chan int64), make(chan struct{})
	go func() {
		short := int64(-1)
		for {
			if c, err := os.Stat(week + ".before-replace"); err == nil && c.Size() < fi.Size() {
				short = c.Size()
			}
			select {
			case <-stop:
				seen <- short
				return
			default:
			}
		}
	}()
	_, err = h.saveCmd("aggregate", "2026-01-10", "--replace")
	close(stop)
	if short := <-seen; err != nil || short >= 0 {
		t.Errorf("%v, a copy of %d bytes was there, want %d", err, short, fi.Size())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(week), ".*")); len(left) != 0 {
		t.Errorf("left behind: %q", left)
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
		for _, older := range []bool{false, true} {
			o.Config = c.then
			if _, _, err := weekAggregate(h.paths(), o, true); err != nil {
				t.Fatal(err)
			}
			if older {
				h.older(filepath.Join(h.root, "weekly", "2026-01-10.json"))
			}
			transcript := readFile(t, h.transcript(4))
			h.lose(4, 4, false)
			o.Config = c.now
			if _, _, err := weekAggregate(h.paths(), o, false); (err != nil) != c.kept {
				t.Errorf("%s, older %t: %v", name, older, err)
			}
			writeFile(t, h.transcript(4), transcript)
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
	gap              bool // its transcript was gone before the week was saved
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
	s.gap = s.metadata && r.Intn(6) == 0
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
		if !s.short {
			n = 10 // more than the transcript has
		}
		writeFile(w.t, w.file(s, "session-meta"), fmt.Sprintf(`{"session_id":%q,"project_path":%q,"start_time":%q,"duration_minutes":30,"user_message_count":%d%s}`,
			s.id, s.project, s.start.Format(time.RFC3339), n, tools))
	}
	n = min(n, 6)
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"type":"user","cwd":%q,"timestamp":%q,"message":{"content":"Build it."}}`+"\n", s.project, s.start.Add(time.Duration(5*i)*time.Minute).Format(time.RFC3339))
	}
	for i := range s.failed {
		fmt.Fprintf(&b, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t%d","name":"Bash","input":{"command":"ls missing"}}]}}`+"\n", i)
		fmt.Fprintf(&b, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t%d","is_error":true,"content":"ls: missing: No such file or directory"}]}}`+"\n", i)
	}
	if !s.gap {
		writeFile(w.t, w.file(s, "projects"), b.String())
	}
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
			switch s.facets {
			case "":
				w.facets(s)
			case "facets":
				s.facets, s.quote = "weekly-facets", "friction_detail"
			}
		}
		w.write(s)
	}
}

// lose takes away any one thing of any one session, counted or not, and says
// which.
func (w *inventedWeek) lose() string {
	type thing struct {
		s    *inventedSession
		what string
		dirs []string
	}
	var all []thing
	for _, s := range w.sessions {
		all = append(all, thing{s, "a session", []string{"projects", "session-meta", "facets", "weekly-facets"}})
		if s.metadata {
			all = append(all, thing{s, "metadata", []string{"session-meta"}})
		}
		if !s.gap {
			all = append(all, thing{s, "a transcript", []string{"projects"}})
		}
		if s.facets != "" {
			all = append(all, thing{s, "facets", []string{s.facets}})
		}
	}
	x := all[w.rng.Intn(len(all))]
	w.remove(x.s, x.dirs...)
	return x.what
}

// shrunk names what is lower in the week saved again. The rates, the median and
// how it was made are no counts.
func shrunk(t *testing.T, before, after string) []string {
	t.Helper()
	var out []string
	var walk func(at string, a, b any)
	walk = func(at string, a, b any) {
		switch a := a.(type) {
		case map[string]any:
			m, _ := b.(map[string]any)
			for k, v := range a {
				switch k {
				case "rates", "per_session", "median_response_seconds", "generated_at", "window", "sources":
				default:
					walk(at+"."+k, v, m[k])
				}
			}
		case []any:
			if l, _ := b.([]any); len(l) < len(a) {
				out = append(out, at)
			}
		case float64:
			if n, _ := b.(float64); n < a {
				out = append(out, fmt.Sprintf("%s from %v to %v", at, a, n))
			}
		}
	}
	var a, b any
	if err := errors.Join(json.Unmarshal([]byte(before), &a), json.Unmarshal([]byte(after), &b)); err != nil {
		t.Fatal(err)
	}
	walk("", a, b)
	return out
}

// TestThousandInventedWeeks: a week that was never saved, one that grew and one
// that is saved again as it is are all saved, with whatever was missing from
// the start. Then any one thing is taken away, and half of the weeks get another
// session as well. The week stays, byte for byte, or it is saved and holds no
// less than before.
func TestThousandInventedWeeks(t *testing.T) {
	cfg := store.Config{ExcludeProjectGlobs: []string{"/scratch/*"}}
	dir := t.TempDir()
	kept, saved := map[string]int{}, map[string]int{}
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

		over := time.Date(2026, 1, 10, 23, 59, 59, 0, time.UTC)
		first, from := over, over.AddDate(0, 0, -7) // later sessions are found late
		if w.rng.Intn(2) == 0 {
			first = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC) // --end left out, at noon
			from = first.Add(time.Minute)
		}
		for range 1 + w.rng.Intn(5) {
			w.add(first.AddDate(0, 0, -7), first)
		}
		if err := save(first); err != nil {
			t.Fatalf("seed %d, never saved: %v", seed, err)
		}
		if err := save(first); err != nil {
			t.Fatalf("seed %d, as it is: %v", seed, err)
		}
		w.grow(from, over)
		if err := save(over); err != nil {
			t.Fatalf("seed %d, grown: %v", seed, err)
		}

		before := readFile(t, week)
		what := w.lose()
		if w.rng.Intn(2) == 0 {
			w.add(from, over)
		}
		err := save(over)
		after := readFile(t, week)
		switch {
		case err == nil:
			saved[what]++
			if less := shrunk(t, before, after); len(less) > 0 {
				t.Errorf("seed %d, %s gone: saved with less: %q", seed, what, less)
			}
		case !strings.Contains(err.Error(), "the saved week 2026-01-10 was kept") || after != before:
			t.Errorf("seed %d, %s gone: %v, the file is the same: %t", seed, what, err, after == before)
		default:
			kept[what]++
		}
		if copies, _ := filepath.Glob(week + ".*"); len(copies) > 0 {
			t.Errorf("seed %d: copies %q", seed, copies)
		}
		if err := os.RemoveAll(home); err != nil {
			t.Fatal(err)
		}
	}
	for _, what := range []string{"a session", "a transcript", "facets", "metadata"} {
		if kept[what] < 50 {
			t.Errorf("%s: only %d weeks were kept", what, kept[what])
		}
		// Of a short session, or one that the config leaves out.
		if what != "a session" && saved[what] < 50 {
			t.Errorf("%s: only %d weeks were saved", what, saved[what])
		}
	}
	t.Logf("kept after a loss: %v, saved since nothing was lost: %v", kept, saved)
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
