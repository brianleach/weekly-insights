package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

const ownLine = "- Read the file first."

// ownHome has a line in the global CLAUDE.md or in that of the project, a saved
// week of 6 failed edits before it and one of bad times 3 after it.
func ownHome(t *testing.T, global bool, bad int) (h *projectHome, opt coach.Options, md string) {
	t.Helper()
	h = newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, bad)
	h.aggregate("2026-01-10", "2026-01-24")
	opt = coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Write: true, Now: projectNow}
	md = filepath.Join(h.claude, "CLAUDE.md")
	if !global {
		opt.Project, md = h.project, filepath.Join(h.project, "CLAUDE.md")
	}
	writeFile(t, md, "# Mine\n\n"+ownLine+"\n")
	return h, opt, md
}

func (h *projectHome) track(opt coach.Options, since string) (string, error) {
	h.t.Helper()
	var out bytes.Buffer
	err := trackLine(&out, flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, opt, ownLine, "edit_before_read", since)
	return out.String(), err
}

func (h *projectHome) own(opt coach.Options) []coach.Verdict {
	h.t.Helper()
	vs, err := runOwnCheck(h.paths(), store.Config{}, savedOnce(h.paths()), h.reports(), h.claude, opt.Project, opt.Now)
	if err != nil {
		h.t.Fatal(err)
	}
	return vs
}

// TestTrackedLineIsJudged: a line is tracked, judged by the weeks after it,
// edited, tracked again and untracked, and CLAUDE.md never changes.
func TestTrackedLineIsJudged(t *testing.T) {
	for _, global := range []bool{true, false} {
		for bad, want := range map[int]string{0: coach.OutcomeStuck, 2: coach.OutcomeHolding, 5: coach.OutcomeRegressed} {
			t.Run(map[bool]string{true: "global ", false: "project "}[global]+want, func(t *testing.T) {
				h, opt, md := ownHome(t, global, bad)
				var scope []string
				if !global {
					scope = []string{"--project", h.project}
				}
				before := tree(t, h.home)
				dry := opt
				dry.Write = false
				out, err := h.track(dry, "2026-01-11")
				if err != nil || !strings.Contains(out, "the week that ended 2026-01-10, 6 failed calls") || !strings.Contains(out, "dry run") {
					t.Fatalf("%s%v", out, err)
				}
				if !reflect.DeepEqual(tree(t, h.home), before) {
					t.Error("the dry run wrote something")
				}
				if _, err := h.track(opt, "2026-01-11"); err != nil {
					t.Fatal(err)
				}
				after := tree(t, h.home)
				file := filepath.Join(h.reports(), "coach", "tracked.jsonl")
				if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
					t.Fatalf("%v, %v", fi, err)
				}
				for path := range after {
					if strings.HasSuffix(path, filepath.Join("coach", "lock")) {
						continue
					}
					if _, was := before[path]; !was && !strings.HasPrefix(file, filepath.Join(h.home, path)) && !strings.HasPrefix(file, path) {
						t.Errorf("wrote %s", path)
					}
				}
				toCheck := "\nunchecked, for a verdict: weekly-insights coach check"
				if !global {
					toCheck += " --project " + coach.ShellQuote(h.project)
				}
				if hist, err := h.history(scope...); err != nil || !strings.Contains(hist, toCheck+"\n") {
					t.Errorf("history before a check: %s%v", hist, err)
				}
				vs := h.own(opt)
				// A project's empty week between the two counts as one too.
				weeks := map[bool]int{true: 1, false: 2}[global]
				if len(vs) != 1 || vs[0].Outcome != want || vs[0].Weeks != weeks || !vs[0].Yours || vs[0].Project != opt.Project {
					t.Fatalf("%+v", vs)
				}
				id := vs[0].ID
				hist, err := h.history(scope...)
				if err != nil || strings.Contains(hist, toCheck) || !strings.Contains(hist, "yours: ") || !strings.Contains(hist, want+", 6 to ") || !strings.Contains(hist, ownLine) {
					t.Errorf("history: %s%v", hist, err)
				}
				var data struct {
					Fixes []coach.FixHistory `json:"fixes"`
					Yours []coach.OwnLine    `json:"yours"`
				}
				js, err := h.history(append([]string{"--json"}, scope...)...)
				if err != nil || json.Unmarshal([]byte(js), &data) != nil || len(data.Fixes) != 0 || len(data.Yours) != 1 || data.Yours[0].ID != id {
					t.Errorf("history --json: %s%v", js, err)
				}

				writeFile(t, md, "# Mine\n\n- Read the whole file first.\n")
				text, err := h.checkCmd(scope...)
				again := "coach track --line 'THE LINE NOW' --for 'edit_before_read'"
				stop := "coach untrack " + id
				if !global {
					again += " --project " + coach.ShellQuote(h.project)
					stop += " --project " + coach.ShellQuote(h.project)
				}
				again += " --claude-dir " + coach.ShellQuote(h.claude) + " --config " + coach.ShellQuote(filepath.Join(h.home, "config.json")) +
					" --root " + coach.ShellQuote(h.root) + "\n"
				if err != nil || !strings.Contains(text, "  not found  ") || !strings.Contains(text, again) || !strings.Contains(text, stop+"\n") {
					t.Errorf("check after an edit: %s%v", text, err)
				}
				if js, err := h.checkCmd(append([]string{"--json"}, scope...)...); err != nil || !strings.Contains(js, `"not_found"`) || !strings.Contains(js, `"yours": true`) {
					t.Errorf("check --json: %s%v", js, err)
				}

				untrack := func(args ...string) error {
					return cmdCoachUntrack(&bytes.Buffer{}, append(append([]string{id}, scope...), args...))
				}
				if err := untrack(); err != nil || len(h.own(opt)) != 1 {
					t.Errorf("a dry run of untrack: %v", err)
				}
				if err := untrack("--project", ""); err == nil || err.Error() != "--project needs a directory" {
					t.Errorf("untrack with an empty --project: %v", err)
				}
				if err := untrack("--write"); err != nil || len(h.own(opt)) != 0 {
					t.Errorf("untrack: %v", err)
				}
				if got := readFile(t, md); got != "# Mine\n\n- Read the whole file first.\n" {
					t.Errorf("CLAUDE.md is now %q", got)
				}
			})
		}
	}
}

// TestTrackBaseline: the baseline is the last saved week before the line, or
// there is none and nothing is recorded.
func TestTrackBaseline(t *testing.T) {
	for _, c := range []struct {
		name, since string
		prepare     func(*projectHome)
		want        string // in the output, or in the error with refused
		refused     bool
	}{
		{"the day after a week", "2026-01-11", nil, "ended 2026-01-10, 6 failed calls", false},
		{"weeks later", "2026-01-24", nil, "ended 2026-01-10, 6 failed calls", false},
		{"after the second week", "2026-01-25", nil, "ended 2026-01-24, 15 failed calls", false},
		{"no day given", "", nil, "since no --since says when", false},
		{"the day a week ended", "2026-01-10", nil, "no saved week ended before 2026-01-10", true},
		{"before any week", "2025-12-01", nil, "no saved week ended before 2025-12-01", true},
		{"tomorrow", "2026-01-26", nil, "is after today", true},
		{"no day", "last week", nil, "is not a day as YYYY-MM-DD", true},
		{"a lost transcript", "2026-01-11", func(h *projectHome) { h.lose(3, 3, false) }, "9 of 10 transcripts read", true},
		{"a clean week", "2026-01-25", func(h *projectHome) {
			for n := 11; n <= 15; n++ {
				writeFile(h.t, h.transcript(n), "{}\n")
			}
		}, "never be stuck", false},
	} {
		for _, global := range []bool{true, false} {
			h, opt, _ := ownHome(t, global, 5)
			if c.prepare != nil {
				c.prepare(h)
			}
			out, err := h.track(opt, c.since)
			_, statErr := os.Stat(filepath.Join(h.reports(), "coach", "tracked.jsonl"))
			if c.refused {
				// What to do next, except where the day itself is wrong.
				next := strings.HasSuffix(fmt.Sprint(err), "; save one under another date: weekly-insights week --all --end DAY")
				if err == nil || !strings.Contains(err.Error(), c.want) || statErr == nil || next == strings.HasPrefix(c.want, "is ") {
					t.Errorf("%s, global %t: %v, %v", c.name, global, err, statErr)
				}
			} else if err != nil || !strings.Contains(out, c.want) || statErr != nil {
				t.Errorf("%s, global %t: %s%v, %v", c.name, global, out, err, statErr)
			}
		}
	}
}

// TestTrackProjectBaseline: a project's line is counted from the project's own
// sessions, whatever the saved week holds.
func TestTrackProjectBaseline(t *testing.T) {
	h, opt, _ := ownHome(t, false, 5)
	h.week(filepath.Join(h.home, "work", "other"), baseWeek, 10, 3)
	h.aggregate("2026-01-10")
	if out, err := h.track(opt, "2026-01-11"); err != nil || !strings.Contains(out, "ended 2026-01-10, 6 failed calls") {
		t.Errorf("%s%v", out, err)
	}
	h, opt, _ = ownHome(t, true, 5)
	h.week(filepath.Join(h.home, "work", "other"), baseWeek, 10, 3)
	h.aggregate("2026-01-10")
	if out, err := h.track(opt, "2026-01-11"); err != nil || !strings.Contains(out, "ended 2026-01-10, 15 failed calls") {
		t.Errorf("global: %s%v", out, err)
	}
}

// TestTrackCommand runs the command itself, on the real clock.
func TestTrackCommand(t *testing.T) {
	h, _, _ := ownHome(t, true, 5)
	cfg := filepath.Join(h.home, "config.json")
	writeFile(t, cfg, `{"exclude_project_globs":[]}`)
	track := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := cmdCoachTrack(&out, append([]string{"--root", h.root, "--config", cfg}, args...))
		return out.String(), err
	}
	full := []string{"--line", ownLine, "--for", "edit_before_read", "--since", "2026-01-11"}
	if out, err := track("--list"); err != nil || out != coach.ProblemsText() {
		t.Errorf("--list: %s%v", out, err)
	}
	for want, args := range map[string][]string{
		"usage: ":                         {"--line", ownLine},
		"coach track --list names":        {"--for", "edit_before_read"},
		"takes one of these":              {"--line", ownLine, "--for", "being slow"},
		"unexpected argument \"extra\"":   append(full[:len(full):len(full)], "extra"),
		"--project needs a directory":     append(full[:len(full):len(full)], "--project", ""),
		"the Claude config directory: it": append(full[:len(full):len(full)], "--project", h.claude),
	} {
		if _, err := track(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if out, err := track(full...); err != nil || !strings.Contains(out, "dry run") {
		t.Errorf("a dry run: %s%v", out, err)
	}
	next := "weekly-insights coach check --config " + coach.ShellQuote(cfg) + " --root " + coach.ShellQuote(h.root) + "\n"
	if out, err := track(append(full, "--write")...); err != nil || !strings.Contains(out, "tracked: recorded") || !strings.Contains(out, next) {
		t.Errorf("--write: %s%v", out, err)
	}
	writeFile(t, filepath.Join(h.project, "CLAUDE.md"), ownLine+"\n")
	if out, err := track(append(full, "--project", h.project, "--write")...); err != nil || !strings.Contains(out, "coach check --project "+coach.ShellQuote(h.project)+" --config ") {
		t.Errorf("--write in a project: %s%v", out, err)
	}
	recs, err := coach.TrackedRecords(h.reports(), "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("%+v, %v", recs, err)
	}
	if err := cmdCoachUntrack(&bytes.Buffer{}, []string{recs[0].ID, "--write"}); err != nil {
		t.Fatal(err)
	}
	if hist, err := h.history(); err != nil || !strings.Contains(hist, "  unchecked  ") || strings.Contains(hist, "for a verdict") {
		t.Errorf("history of an untracked line: %s%v", hist, err)
	}
	if err := cmdCoachUntrack(&bytes.Buffer{}, nil); err == nil || err.Error() != untrackUsage {
		t.Errorf("untrack without an ID: %v", err)
	}
}

// said gives sessions from to to a transcript with something to read in it.
func (h *projectHome) said(from, to int) {
	h.t.Helper()
	for n := from; n <= to; n++ {
		writeFile(h.t, h.transcript(n), `{"type":"user","message":{"content":"Build it."}}`+"\n")
	}
}

// corrections gives sessions from to to facets with the quote.
func (h *projectHome) corrections(from, to int, quote string) {
	h.t.Helper()
	for n := from; n <= to; n++ {
		h.facets(n, map[string]any{"user_corrections": []string{quote}})
	}
}

// timed gives session n a transcript that its metadata can be summarized from.
func (h *projectHome) timed(n int) {
	h.t.Helper()
	line := `{"type":"user","cwd":%q,"timestamp":%q,"message":{"content":"Build it."}}` + "\n"
	writeFile(h.t, h.transcript(n), fmt.Sprintf(line+line, h.project, baseWeek.Format(time.RFC3339), h.project, baseWeek.Add(time.Hour).Format(time.RFC3339)))
}

// messages sets how many messages of the user session n has.
func (h *projectHome) messages(n, count int) {
	h.t.Helper()
	path := filepath.Join(h.root, "session-meta", sessionID(n)+".json")
	writeFile(h.t, path, regexp.MustCompile(`"user_message_count":\d+`).ReplaceAllString(readFile(h.t, path), fmt.Sprintf(`"user_message_count":%d`, count)))
}

func (h *projectHome) loseFacets(n int) {
	h.t.Helper()
	if err := os.Remove(filepath.Join(h.root, "weekly-facets", sessionID(n)+".json")); err != nil {
		h.t.Fatal(err)
	}
}

// TestFillFacetsKeepsTheSavedWeek: the command is printed only when saving the
// week again, which it does, cannot lose anything that is saved.
func TestFillFacetsKeepsTheSavedWeek(t *testing.T) {
	const label = "2026-01-10"
	inDay := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	other := store.Config{ExcludeProjectGlobs: []string{"*/other"}}
	metadata := func(h *projectHome) string { return filepath.Join(h.root, "session-meta", sessionID(3)+".json") }
	used := func(h *projectHome) {
		h.timed(3)
		writeFile(h.t, metadata(h), strings.Replace(readFile(h.t, metadata(h)), "{", `{"tool_counts":{"Bash":4},`, 1))
	}
	unused := func(h *projectHome) {
		if err := os.Remove(metadata(h)); err != nil {
			h.t.Fatal(err)
		}
	}
	const fill = "fill"
	for name, c := range map[string]struct {
		before  func(*projectHome) // the week is saved
		change  func(*snapshot.Snapshot)
		prepare func(*projectHome) // after the week was saved
		end     time.Time          // of the saved week, else the end of its day
		project bool               // for a line of the project
		early   bool               // a session on the first day, before the time of day of end
		cfg     store.Config
		now     time.Time
		want    string // the reason, else the command is expected
		older   string // the same for a week that does not note its sources, where it differs; fill is the command
	}{
		"all there":                      {},
		"every session gone":             {prepare: func(h *projectHome) { h.lose(1, 10, true) }, want: "10 of the 10 sessions saved for it are gone"},
		"the ones with facets gone":      {prepare: func(h *projectHome) { h.lose(1, 5, true) }, want: "5 of the 10 sessions saved for it are gone"},
		"the ones without gone":          {prepare: func(h *projectHome) { h.lose(6, 10, true) }, want: "5 of the 10 sessions saved for it are gone"},
		"their transcripts gone":         {prepare: func(h *projectHome) { h.lose(6, 8, false) }, want: "facets cannot be made for 3 of its sessions"},
		"an empty transcript":            {prepare: func(h *projectHome) { writeFile(h.t, h.transcript(6), "{}\n") }, want: "facets cannot be made for 1 of its sessions"},
		"other transcripts gone":         {prepare: func(h *projectHome) { h.lose(3, 5, false) }, want: "3 of its transcripts are gone, and failed calls saved for it may be in them"},
		"transcripts with failures gone": {prepare: func(h *projectHome) { h.lose(1, 2, false) }, want: "2 of its transcripts are gone, and failed calls saved for it may be in them"},
		"no failed calls saved": {before: func(h *projectHome) { h.said(1, 2) }, prepare: func(h *projectHome) { h.lose(1, 5, false) },
			want: "5 of its transcripts are gone, and what is saved from them for its projects would be lost", older: fill},
		"no failed calls, before projects were saved": {before: func(h *projectHome) { h.said(1, 2) },
			change: func(s *snapshot.Snapshot) { s.ByProject = nil }, prepare: func(h *projectHome) { h.lose(1, 5, false) }},
		"saved before they were counted": {change: func(s *snapshot.Snapshot) { s.Failures, s.ByProject = nil, nil }, prepare: func(h *projectHome) { h.lose(1, 5, false) }},
		"metadata gone": {before: used, prepare: unused, want: "the metadata from /insights of 1 of its sessions is gone",
			older: "1 of its sessions have no metadata from /insights, and tool calls, tokens or changed lines saved for it may have come from there"},
		"metadata without counts gone":   {before: func(h *projectHome) { h.timed(3) }, prepare: unused, want: "the metadata from /insights of 1 of its sessions is gone", older: fill},
		"never had metadata":             {before: func(h *projectHome) { used(h); h.timed(4); h.loseMetadata(4, 4) }, older: "1 of its sessions have no metadata"},
		"saved by a clock that is wrong": {change: func(s *snapshot.Snapshot) { s.GeneratedAt = "2025-01-01T00:00:00Z" }},
		"too short by the transcript":    {prepare: func(h *projectHome) { h.messages(3, 1) }, want: "1 of the 10 sessions counted in it are too short"},
		"metadata of a project line":     {before: used, prepare: unused, project: true},
		"facets with corrections gone":   {prepare: func(h *projectHome) { h.loseFacets(3) }, want: "the facets of 1 of its sessions are gone"},
		"only those of /insights left": {prepare: func(h *projectHome) {
			h.loseFacets(3)
			if err := os.Mkdir(filepath.Join(h.root, "facets"), 0o700); err != nil {
				h.t.Fatal(err)
			}
			writeFile(h.t, filepath.Join(h.root, "facets", sessionID(3)+".json"), "{}")
		}, want: "the facets of 1 of its sessions are gone"},
		"facets with a friction detail gone": {before: func(h *projectHome) { h.facets(3, map[string]any{"friction_detail": "It guessed."}) },
			prepare: func(h *projectHome) { h.loseFacets(3); h.quiet(6, 6) }, want: "the facets of 1 of its sessions are gone"},
		"a later session beside one gone": {before: func(h *projectHome) {
			h.add(h.project, inDay.AddDate(0, 0, -7).Add(6*time.Hour), nil) // the evening before the week
		}, change: func(s *snapshot.Snapshot) { s.GeneratedAt = inDay.Format(time.RFC3339) }, prepare: func(h *projectHome) {
			h.add(h.project, inDay.Add(2*time.Hour), nil)
			h.said(12, 12)
			h.lose(6, 6, true)
		}, want: "1 of the 10 sessions saved for it are gone"},
		"one grown beside one left out": {before: func(h *projectHome) {
			h.add(filepath.Join(h.home, "work", "other"), baseWeek, nil)
			h.add(h.project, baseWeek, nil)
			h.said(11, 12)
			h.messages(12, 1)
		}, prepare: func(h *projectHome) { h.messages(12, 10) }, cfg: other, want: "the config now leaves out 1 of the 11 sessions"},
		"left out by the config":     {cfg: store.Config{ExcludeProjectGlobs: []string{"*/demo-app"}}, want: "the config now leaves out 10 of the 10 sessions"},
		"saved during a day":         {end: inDay},
		"and a session at its start": {end: inDay, early: true, want: "would drop 1 of its sessions"},
		"its last day not over":      {end: inDay, now: inDay.Add(time.Hour), want: "its last day is not over, and saving it again takes whole days; try again tomorrow"},
		"that and one at its start":  {end: inDay, now: inDay.Add(time.Hour), early: true, want: "would drop 1 of its sessions"},
		"that and transcripts gone":  {end: inDay, now: inDay.Add(time.Hour), prepare: func(h *projectHome) { h.lose(3, 5, false) }, want: "3 of its transcripts are gone"},
		"that and no facets possible": {end: inDay, now: inDay.Add(time.Hour), before: func(h *projectHome) { h.said(1, 2) }, prepare: func(h *projectHome) { h.lose(6, 8, false) },
			want: "facets cannot be made for 3 of its sessions"},
	} {
		for _, older := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, older %t", name, older), func(t *testing.T) {
				h := newProjectHome(t)
				h.week(h.project, baseWeek, 10, 2)
				h.said(3, 10)
				h.corrections(1, 5, "Use tabs.")
				if c.early {
					h.add(h.project, inDay.AddDate(0, 0, -7).Add(time.Hour), nil)
					h.corrections(11, 11, "Stop.")
				}
				if c.before != nil {
					c.before(h)
				}
				if c.end.IsZero() {
					c.end = time.Date(2026, 1, 10, 23, 59, 59, 0, time.UTC)
				}
				if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: c.end}, false); err != nil {
					t.Fatal(err)
				}
				saved, err := snapshot.LoadWindow(h.paths(), label, 7)
				if err != nil {
					t.Fatal(err)
				}
				want := c.want
				if older {
					saved.Sources = nil
					if c.older != "" {
						want = strings.TrimPrefix(c.older, fill)
					}
				}
				if c.change != nil {
					c.change(&saved)
				}
				if _, err := snapshot.Save(h.paths(), saved); err != nil {
					t.Fatal(err)
				}
				if c.prepare != nil {
					c.prepare(h)
				}
				if c.now.IsZero() {
					c.now = projectNow
				}
				if c.project {
					if got := fillFacets(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), c.cfg, h.project, saved, c.now, "do NEXT"); got != "to fill them: weekly-insights extract --all --days 7 --end '2026-01-10'" {
						t.Error(got)
					}
					return
				}
				got := fillFacets(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), c.cfg, "", saved, c.now, "do NEXT")
				if want != "" {
					if c.early {
						// The count of a project does not come from the saved week.
						extract := "to fill them: weekly-insights extract --all --days 7 --end '2026-01-10'"
						if got := fillFacets(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), c.cfg, h.project, saved, c.now, "do NEXT"); got != extract {
							t.Errorf("for a project: %s", got)
						}
					}
					if !strings.HasPrefix(got, "this week cannot be used: ") || !strings.Contains(got, want) || strings.Contains(got, "weekly-insights") || strings.HasSuffix(got, "; do NEXT") == strings.HasSuffix(got, "tomorrow") {
						t.Error(got)
					}
					return
				}
				if got != "to fill them: weekly-insights extract --all --days 7 --end '2026-01-10' && weekly-insights aggregate --quiet --days 7 --end '2026-01-10'" {
					t.Fatal(got)
				}
				h.corrections(6, 10, "Use tabs.")
				h.aggregate(label)
				again, err := snapshot.LoadWindow(h.paths(), label, 7)
				if err != nil || again.Sessions.Substantive != saved.Sessions.Substantive || again.Sessions.WithFacets != 10 ||
					len(again.UserCorrections) != 10 || saved.Failures != nil && again.Failures.Total != saved.Failures.Total {
					t.Errorf("saved again as %+v, %+v, %v", again.Sessions, again.Failures, err)
				}
			})
		}
	}
}

// TestFillFacetsCountsTheSessionsOfTheWeek: only sessions the line is counted
// from can stand in the way of the command, however many need facets.
func TestFillFacetsCountsTheSessionsOfTheWeek(t *testing.T) {
	config := store.Config{ExcludeProjectGlobs: []string{"*/other"}}
	for name, c := range map[string]struct {
		n       int  // sessions without facets
		other   bool // and one in another project, with no transcript left
		cfg     store.Config
		project bool
		change  func(*snapshot.Snapshot)
		refused bool
	}{
		"more than one run of extract takes": {n: 25},
		"a project beside another":           {n: 10, other: true, project: true},
		"another that the config leaves out": {n: 10, other: true, cfg: config},
		"another that counts":                {n: 10, other: true, refused: true},
		"saved without its failures":         {n: 10, change: func(s *snapshot.Snapshot) { s.Failures = nil }},
	} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, c.n, 0)
		h.said(1, c.n)
		if c.other {
			h.add(filepath.Join(h.home, "work", "other"), baseWeek, nil)
			h.lose(h.sessions, h.sessions, false)
		}
		saved, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: time.Date(2026, 1, 10, 23, 59, 59, 0, time.UTC), Config: c.cfg}, false)
		if err != nil {
			t.Fatal(err)
		}
		if c.change != nil {
			c.change(&saved)
		}
		project := ""
		if c.project {
			project = h.project
		}
		got := fillFacets(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), c.cfg, project, saved, projectNow, "do NEXT")
		if want := map[bool]string{false: "to fill them: ", true: "this week cannot be used: facets cannot be made for 1 "}[c.refused]; !strings.HasPrefix(got, want) {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// TestTrackRefusesALateEdit: the line goes while the baseline is counted.
func TestTrackRefusesALateEdit(t *testing.T) {
	for _, global := range []bool{true, false} {
		h, opt, md := ownHome(t, global, 0)
		collect := collectFailures
		t.Cleanup(func() { collectFailures = collect })
		collectFailures = func(p store.Paths, ss []model.Session) ([]failures.Failure, int) {
			writeFile(t, md, "# Mine\n\n- Something else.\n")
			return collect(p, ss)
		}
		before := lstree(t, h.root)
		if out, err := h.track(opt, "2026-01-11"); err == nil || !strings.Contains(err.Error(), "no whole line of ") || !strings.HasSuffix(err.Error(), "CLAUDE.md says that") {
			t.Errorf("global %v: %s%v", global, out, err)
		}
		if recs, err := coach.TrackedRecords(h.reports(), opt.Project); err != nil || len(recs) != 0 || !reflect.DeepEqual(lstree(t, h.root), before) {
			t.Errorf("global %v: records %+v, %v", global, recs, err)
		}
		collectFailures = collect
	}
}

// TestLaterFailuresHideNoLostOnes: a week was saved at noon. As many calls
// failed after that as were in the two transcripts that are gone since.
func TestLaterFailuresHideNoLostOnes(t *testing.T) {
	noon := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	for name, goesOn := range map[string]bool{"in a new session": false, "in a session that goes on": true} {
		t.Run(name, func(t *testing.T) {
			h, opt, _ := ownHome(t, true, 0)
			h.week(h.project, baseWeek, 4, 0) // sessions 21 to 24, beside 1 to 10
			h.week(h.project, baseWeek, 10, 0)
			h.add(h.project, noon.Add(-30*time.Minute), nil)
			h.said(3, 10)
			h.said(21, 35)
			h.corrections(1, 10, "Use tabs.")
			h.corrections(25, 35, "Stop.")
			saved, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: noon}, false)
			if err != nil || saved.Sessions.Substantive != 25 || saved.Sessions.WithFacets != 21 || saved.Failures.Total != 6 {
				t.Fatalf("%+v, %+v, %v", saved.Sessions, saved.Failures, err)
			}
			if goesOn {
				h.sessions-- // written again, with what came after the save
				h.add(h.project, noon.Add(-30*time.Minute), nil, sleepChain, missingPath)
			} else {
				h.add(h.project, noon.Add(3*time.Hour), nil, sleepChain, missingPath)
			}
			h.lose(1, 2, false)
			week := filepath.Join(h.root, "weekly", "2026-01-10.json")
			before := readFile(t, week)
			var out bytes.Buffer
			err = trackLine(&out, flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, opt, ownLine, "correction:Use tabs.", "2026-01-11")
			if err == nil || !strings.HasSuffix(err.Error(), "this week cannot be used: 2 of its transcripts are gone, and failed calls saved for it may be in them; save one under another date: weekly-insights week --all --end DAY") {
				t.Errorf("%s%v", out.String(), err)
			}
			if strings.Contains(fmt.Sprint(err), "weekly-insights aggregate") {
				h.aggregate("2026-01-10")
			}
			if readFile(t, week) != before {
				t.Error("the saved week changed")
			}
		})
	}
}

// TestGoneSessionsEraseNoWeek follows what track and check print when sessions
// of a saved week are gone, all or half. The week stays as it was saved.
func TestGoneSessionsEraseNoWeek(t *testing.T) {
	for _, global := range []bool{true, false} {
		for _, from := range []int{1, 6} { // the first five sessions of a week have facets
			for _, later := range []bool{false, true} {
				h, opt, _ := ownHome(t, global, 0)
				h.said(1, 20)
				label, first := "2026-01-10", 1
				if later {
					h.corrections(1, 10, "Use tabs.")
					label, first = "2026-01-24", 11
				}
				h.corrections(first, first+4, "Use tabs.")
				h.aggregate("2026-01-10", "2026-01-24")
				week := filepath.Join(h.root, "weekly", label+".json")
				track := func() string {
					var out bytes.Buffer
					err := trackLine(&out, flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, opt, ownLine, "correction:Use tabs.", "2026-01-11")
					return fmt.Sprint(out.String(), err)
				}
				if later {
					if out := track(); !strings.Contains(out, "tracked: ") {
						t.Fatal(out)
					}
				}
				before := readFile(t, week)
				h.lose(first+from-1, first+9, true)
				var said, want string
				if gone := fmt.Sprint(11 - from); later {
					vs := h.own(opt)
					said = ownCommands(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, opt.Project, vs, projectNow)
					want = "this week cannot be used: " + gone + " of the 10 sessions saved for it are gone"
					if !global {
						want = "" // the project's own window is short now, and facets are no help
					}
					if vs[0].Outcome != coach.OutcomeUnmeasurable {
						t.Errorf("global %t, from %d: %+v", global, from, vs[0])
					}
				} else {
					said = track()
					want = "this week cannot be used: " + gone + " of the 10 sessions saved for it are gone"
					if !global {
						want = gone + " of the 10 sessions saved for the week that ended 2026-01-10 are gone"
					}
				}
				if !strings.Contains(said, want) || (want == "" && said != "") || strings.Contains(said, "to fill them") ||
					(want != "" && !strings.HasSuffix(strings.TrimSpace(said), "; save one under another date: weekly-insights week --all --end DAY")) {
					t.Errorf("global %t, from %d, later %t: %s", global, from, later, said)
				}
				if strings.Contains(said, "weekly-insights aggregate") {
					h.aggregate(label)
				}
				if readFile(t, week) != before {
					t.Errorf("global %t, from %d, later %t: the saved week changed", global, from, later)
				}
			}
		}
	}
}

// TestTrackCorrectionNeedsEveryFacet: a correction is refused, and later not
// judged, until each session of the week has facets, and both times the command
// that fills them is printed.
func TestTrackCorrectionNeedsEveryFacet(t *testing.T) {
	for _, global := range []bool{true, false} {
		h, opt, _ := ownHome(t, global, 0)
		h.said(1, 20)
		cfg := filepath.Join(h.home, "config.json")
		writeFile(t, cfg, `{"exclude_project_globs":[]}`)
		files := " --config " + coach.ShellQuote(cfg) + " --root " + coach.ShellQuote(h.root)
		var scope []string
		if !global {
			scope = []string{"--project", h.project}
		}
		fill := func(week, files string) string {
			window := " --days 7 --end '" + week + "'" + files
			if !global {
				return "to fill them: weekly-insights extract --all" + window
			}
			return "to fill them: weekly-insights extract --all" + window + " && weekly-insights aggregate --quiet" + window
		}
		track := func() (string, error) {
			var out bytes.Buffer
			err := cmdCoachTrack(&out, append([]string{"--root", h.root, "--config", cfg, "--line", ownLine, "--for", "correction:Use tabs.",
				"--since", "2026-01-11", "--write"}, scope...))
			return out.String(), err
		}
		refused := func(missing string) {
			t.Helper()
			if _, err := track(); err == nil || !strings.Contains(err.Error(), missing+" of 10 sessions have no facets") || !strings.HasSuffix(err.Error(), fill("2026-01-10", files)) {
				t.Errorf("global %t: %v", global, err)
			}
			if _, err := os.Stat(filepath.Join(h.reports(), "coach", "tracked.jsonl")); err == nil {
				t.Errorf("global %t: a refusal was recorded", global)
			}
		}
		h.corrections(1, 4, "Use tabs.")
		h.corrections(5, 5, "Stop.")
		h.aggregate("2026-01-10")
		refused("5")
		h.corrections(6, 10, "Stop.")
		if global {
			refused("5") // the saved week does not have them yet
		}
		h.aggregate("2026-01-10")
		if out, err := track(); err != nil || !strings.Contains(out, "ended 2026-01-10, 4 sessions") {
			t.Fatalf("global %t: %s%v", global, out, err)
		}

		h.corrections(11, 15, "Stop.")
		h.aggregate("2026-01-24")
		if !global {
			// A project needs no saved week after the baseline.
			if err := os.Remove(filepath.Join(h.root, "weekly", "2026-01-24.json")); err != nil {
				t.Fatal(err)
			}
		}
		check := func() (coach.Verdict, string) {
			vs := h.own(opt)
			return vs[0], ownCommands(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, opt.Project, vs, projectNow)
		}
		if v, next := check(); v.Outcome != coach.OutcomeUnmeasurable || v.Reason != "window 2026-01-24: 5 of 10 facets read" ||
			next != "unmeasurable, facets are missing; "+fill("2026-01-24", "")+"\n" {
			t.Errorf("global %t: %+v\n%s", global, v, next)
		}
		h.corrections(16, 20, "Stop.")
		h.aggregate("2026-01-24")
		if v, next := check(); v.Outcome != coach.OutcomeStuck || v.Reason != "4 to 0" || next != "" {
			t.Errorf("global %t: %+v\n%s", global, v, next)
		}
	}
}

// TestTrackedLinesMoveNothing: the proposals, their order, the history of the
// fixes, the input of a draft and the week's pages are the same with and
// without tracked lines that regressed.
func TestTrackedLinesMoveNothing(t *testing.T) {
	w := newWeekProjects(t)
	dir := w.fix("demo-app", 5)
	h, first := w.projectHome, w.base.Format("2006-01-02")
	// What a draft is made for, in the last week: friction and failures that no
	// rule covers. The week before has facets too, so the two can be compared.
	for i, at := range []time.Time{w.base.AddDate(0, 0, -2), w.base.AddDate(0, 0, 11), w.base.AddDate(0, 0, 11), w.base.AddDate(0, 0, 11)} {
		h.add(filepath.Join(h.home, "work", "other"), at.Add(10*time.Hour), nil, failure{"mcp__notes__search", `{}`, "the server did not answer"})
		h.facets(h.sessions, map[string]any{"session_id": sessionID(h.sessions), "underlying_goal": "fix", "goal_categories": map[string]int{"bug_fixing": 1},
			"outcome": "fully_achieved", "user_satisfaction_counts": map[string]int{"satisfied": 1}, "claude_helpfulness": "very_helpful",
			"session_type": "single_task", "friction_counts": map[string]int{"wrong_approach": 2 * i}, "primary_success": "none", "brief_summary": "fixed"})
	}
	h.aggregate(first)
	ps := byRule(h.coach("--end", first), coach.RuleHarness)
	if _, err := coach.Apply(ps, w.options("", first)); err != nil || len(ps) != 1 {
		t.Fatalf("%+v, %v", ps, err)
	}
	mds := map[string]string{"": filepath.Join(h.claude, "CLAUDE.md"), dir: filepath.Join(dir, "CLAUDE.md")}
	for _, md := range mds {
		writeFile(t, md, readFile(t, md)+"\n"+ownLine+"\n")
	}
	outputs := func() map[string]string {
		out := map[string]string{}
		_, bundle, err := w.run()
		if err != nil {
			t.Fatal(err)
		}
		for _, page := range []string{"coach.html", "projects.html", "trend.html", "index.html"} {
			out[page] = readFile(t, filepath.Join(bundle, page))
		}
		for name, scope := range map[string][]string{"global": nil, "project": {"--project", dir}} {
			b, err := json.Marshal(h.coach(append(scope, "--end", w.end())...))
			if err != nil {
				t.Fatal(err)
			}
			out["coach "+name] = regexp.MustCompile(`"checked_at":"[^"]*"`).ReplaceAllString(string(b), "")
			hist, err := h.history(scope...)
			if err != nil {
				t.Fatal(err)
			}
			out["history "+name], _, _ = strings.Cut(hist, "\nyours: ")
		}
		if out["draft"], err = captureStdout(t, func() error {
			return cmdCoach(h.args("--end", w.end(), "--draft", "--dry-run"))
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	outputs() // the first run has no verdicts to rank by yet
	without := outputs()
	if !strings.Contains(without["history global"], ps[0].ID) {
		t.Fatalf("the fixture has no fix:\n%s", without["history global"])
	}
	if d := without["draft"]; !strings.Contains(d, "\nGap: friction:wrong_approach\n") || !strings.Contains(d, "\nGap: failure:mcp_error:notes\n") {
		t.Fatalf("the draft has no gaps:\n%s", d)
	}
	judged := func() {
		for project := range mds {
			vs := h.own(coach.Options{Project: project, Now: time.Now().UTC()})
			if len(vs) != 1 || vs[0].Outcome != coach.OutcomeRegressed {
				t.Fatalf("%+v", vs)
			}
		}
	}
	for project := range mds {
		opt := coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Write: true, Now: time.Now().UTC(), Project: project}
		if _, err := h.track(opt, w.base.AddDate(0, 0, 1).Format("2006-01-02")); err != nil {
			t.Fatal(err)
		}
	}
	judged()
	checks := filepath.Join(h.reports(), "coach", "tracked-checks.jsonl")
	saved := readFile(t, checks)
	for name, got := range outputs() {
		if got != without[name] {
			t.Errorf("%s differs:\n%s\n---\n%s", name, without[name], got)
		}
		if strings.Contains(got, "Read the file first") {
			t.Errorf("%s holds the line", name)
		}
	}
	if readFile(t, checks) != saved {
		t.Error("week judged the tracked lines")
	}
}
