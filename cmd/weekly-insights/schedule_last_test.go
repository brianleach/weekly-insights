package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/schedule"
)

var statusNow = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)

const (
	hour = time.Hour
	day  = 24 * hour
)

// lastRunFixture installs a schedule writing to a directory other than the
// default, pins the clock and dates the install a month back. It returns home
// and the reports directory.
func lastRunFixture(t *testing.T, goos string) (home, reports string) {
	t.Helper()
	home, _ = scheduleFixture(t, goos, true)
	old := scheduleNow
	t.Cleanup(func() { scheduleNow = old })
	scheduleNow = func() time.Time { return statusNow }
	reports = filepath.Join(home, "my$reports")
	if out, err := runSchedule("install", "--out", reports, "--write"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	dateInstall(t, goos, home, 30*day)
	return home, reports
}

func dateInstall(t *testing.T, goos, home string, ago time.Duration) {
	t.Helper()
	for _, p := range schedule.UnitPaths(goos, home) {
		setAge(t, p, ago)
	}
}

func setAge(t *testing.T, path string, ago time.Duration) {
	t.Helper()
	at := statusNow.Add(-ago)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func putFile(t *testing.T, path, content string, ago time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	setAge(t, path, ago)
}

// putBundle writes a bundle directory whose bundle.json is ago old.
func putBundle(t *testing.T, reports, name string, days int, ago time.Duration, steps ...weekStep) {
	t.Helper()
	b, err := marshalIndent(weekBundle{Tool: "weekly-insights", Window: weekWindow{Days: days}, Steps: steps})
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(reports, name, "bundle.json"), string(b), ago)
}

func putLog(t *testing.T, reports, content string, ago time.Duration) {
	t.Helper()
	putFile(t, filepath.Join(reports, "logs", schedule.LogName), content, ago)
}

func statusJSON(t *testing.T) (lastRun, error) {
	t.Helper()
	out, err := runSchedule("status", "--json")
	var r lastRun
	if jerr := json.Unmarshal([]byte(out), &r); jerr != nil {
		t.Fatalf("stdout is not JSON alone: %v\n%s", jerr, out)
	}
	return r, err
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

const laterRun = "a later run wrote to the log and left no report: it is still running or stopped early\n"

func TestScheduleStatusLastRunStates(t *testing.T) {
	good := []weekStep{{Name: "validate", Status: "ok"}, {Name: "coach", Status: "ok"}, {Name: "extract", Status: "skipped", Reason: "--skip-extract"}}
	bad := []weekStep{{Name: "validate", Status: "ok"}, {Name: "insights", Status: "failed", Reason: "exit status 1"}, {Name: "extract", Status: "failed", Reason: "timed out"}}
	const name = "week-7d-2026-12-21"
	stamp := func(ago time.Duration) string {
		return statusNow.Add(-ago).Local().Format("2006-01-02 15:04")
	}
	cases := map[string]struct {
		setup    func(t *testing.T, goos, home, reports string)
		state    string
		steps    []weekStep
		finished time.Duration // age of the run, 0 for none
		log      bool
		want     []string
		absent   []string
		wantErr  string
	}{
		"ok": {
			setup: func(t *testing.T, _, _, reports string) {
				putBundle(t, reports, name, 7, 2*day, good...)
				putLog(t, reports, "done\n", 2*day-hour) // exactly an hour later is still that run
			},
			state: runOK, steps: good, finished: 2 * day, log: true,
			want:   []string{"last 7 day run: finished " + stamp(2*day) + ", 2 ok, 1 skipped, 0 failed\n"},
			absent: []string{"--skip-extract", "missed", laterRun, "done", "scheduled run"},
		},
		"ok without a log": {
			setup: func(t *testing.T, _, _, reports string) { putBundle(t, reports, name, 7, 8*day, good...) },
			state: runOK, steps: good, finished: 8 * day,
			absent: []string{"log:", "missed"},
		},
		"failed": {
			setup: func(t *testing.T, _, _, reports string) { putBundle(t, reports, name, 7, 2*day, bad...) },
			state: runFailed, steps: bad, finished: 2 * day,
			want:    []string{", 1 ok, 0 skipped, 2 failed\n  insights: exit status 1\n  extract: timed out\n"},
			wantErr: "2 step(s) of the last 7 day run failed: insights, extract",
		},
		"stopped early": {
			setup: func(t *testing.T, _, _, reports string) {
				putBundle(t, reports, name, 7, 7*day, good...)
				putLog(t, reports, "1\n2\n3\n4\n5\nkilled\n", 7*day-hour-time.Second)
			},
			state: runStoppedEarly, steps: good, finished: 7 * day, log: true,
			want:    []string{laterRun + "  2\n  3\n  4\n  5\n  killed\n"},
			absent:  []string{"  1\n", "missed"},
			wantErr: "a later run left no report",
		},
		"stopped early, no bundle ever": {
			setup: func(t *testing.T, goos, home, reports string) {
				dateInstall(t, goos, home, day)
				putLog(t, reports, "killed\n", hour)
			},
			state: runStoppedEarly, log: true,
			want:    []string{"no 7 day run has finished yet\n", laterRun + "  killed\n"},
			wantErr: "a later run left no report",
		},
		"missed": {
			setup: func(t *testing.T, _, _, reports string) {
				putBundle(t, reports, name, 7, 10*day, good...)
				putLog(t, reports, "done\n", 10*day)
			},
			state: runMissed, steps: good, finished: 10 * day, log: true,
			want:    []string{"a weekly run was missed: the last 7 day run was 10 days ago\n"},
			absent:  []string{laterRun},
			wantErr: "a weekly run was missed: the last 7 day run was 10 days ago",
		},
		"old reports, reinstalled": {
			setup: func(t *testing.T, goos, home, reports string) {
				putBundle(t, reports, name, 7, 30*day, good...)
				dateInstall(t, goos, home, 8*day)
			},
			state: runOK, steps: good, finished: 30 * day,
			absent: []string{"missed"},
		},
		"dated in the future": {
			setup: func(t *testing.T, _, _, reports string) {
				putBundle(t, reports, name, 7, -clockGrace-time.Second, good...)
			},
			state: runFailed, steps: good, finished: -clockGrace - time.Second,
			want:    []string{"that finish time is in the future"},
			wantErr: "the last 7 day run is dated in the future",
		},
		"a little ahead of the clock": {
			setup: func(t *testing.T, _, _, reports string) { putBundle(t, reports, name, 7, -clockGrace, good...) },
			state: runOK, steps: good, finished: -clockGrace,
			absent: []string{"future"},
		},
		"missed, never finished": {
			setup: func(*testing.T, string, string, string) {},
			state: runMissed,
			want: []string{"no 7 day run has finished yet\n",
				"a weekly run was missed: the schedule was installed 30 days ago\n"},
			wantErr: "a weekly run was missed: the schedule was installed 30 days ago",
		},
		"none on a fresh install": {
			setup: func(t *testing.T, goos, home, _ string) { dateInstall(t, goos, home, 8*day) },
			state: runNone,
			want:  []string{"no 7 day run has finished yet\n"}, absent: []string{"missed", "last 7 day run"},
		},
		"everything wrong at once": {
			setup: func(t *testing.T, _, _, reports string) {
				putBundle(t, reports, name, 7, 10*day, bad...)
				putLog(t, reports, "killed\n", 3*day)
				scheduleExecutable = func() (string, error) { return "/usr/local/bin/weekly-insights", nil }
			},
			state: runStoppedEarly, steps: bad, finished: 10 * day, log: true,
			want: []string{"  insights: exit status 1\n", "a weekly run was missed", laterRun},
			wantErr: "the schedule runs a binary other than this one; 2 step(s) of the last 7 day run failed: insights, extract; " +
				"a weekly run was missed: the last 7 day run was 10 days ago; a later run left no report",
		},
	}
	for _, goos := range []string{"darwin", "linux"} {
		for label, tc := range cases {
			t.Run(goos+"/"+label, func(t *testing.T) {
				home, reports := lastRunFixture(t, goos)
				tc.setup(t, goos, home, reports)
				want := lastRun{Installed: true, Out: reports, State: tc.state, Steps: tc.steps}
				if tc.steps == nil {
					want.Steps = []weekStep{}
				}
				if tc.log {
					want.Log = filepath.Join(reports, "logs", "week.log")
					tc.want = append(tc.want, "log: "+want.Log+"\n")
				}
				if tc.finished != 0 {
					want.FinishedAt = statusNow.Add(-tc.finished).Format(time.RFC3339)
					want.Index = filepath.Join(reports, name, "index.html")
					tc.want = append(tc.want, "report: "+want.Index+"\n")
				}

				before := lstree(t, home)
				out, err := runSchedule("status")
				if errText(err) != tc.wantErr {
					t.Errorf("error = %q, want %q", errText(err), tc.wantErr)
				}
				for _, s := range tc.want {
					if !strings.Contains(out, s) {
						t.Errorf("output lacks %q:\n%s", s, out)
					}
				}
				for _, s := range tc.absent {
					if strings.Contains(out, s) {
						t.Errorf("output has %q:\n%s", s, out)
					}
				}

				got, err := statusJSON(t)
				if errText(err) != tc.wantErr {
					t.Errorf("--json error = %q, want %q", errText(err), tc.wantErr)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("--json:\n%+v\nwant\n%+v", got, want)
				}
				if after := lstree(t, home); after != before {
					t.Errorf("status changed the home:\n%s\nwas\n%s", after, before)
				}
			})
		}
	}
}

func TestScheduleStatusRunsOnlyTheSchedulerQuery(t *testing.T) {
	_, calls := scheduleFixture(t, "linux", true)
	if out, err := runSchedule("install", "--write"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if err := os.Truncate(calls, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := statusJSON(t); err != nil {
		t.Fatal(err)
	}
	if c := readCalls(t, calls); c != "" {
		t.Errorf("--json ran:\n%s", c)
	}
	if _, err := runSchedule("status"); err != nil {
		t.Fatal(err)
	}
	if c := readCalls(t, calls); strings.Count(c, "\n") != 1 || !strings.Contains(c, "list-timers") {
		t.Errorf("status ran:\n%s", c)
	}
}

func TestScheduleStatusNotInstalled(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			home, _ := scheduleFixture(t, goos, true)
			// Reports made by hand do not make an uninstalled schedule talk.
			putBundle(t, filepath.Join(home, "claude-weekly-insights"), "week-7d-2026-12-21", 7, 10*day)
			want := ""
			for _, p := range schedule.UnitPaths(goos, home) {
				want += p + ": not installed\n"
			}
			if out, err := runSchedule("status"); err != nil || out != want {
				t.Errorf("status = %q, %v, want %q", out, err, want)
			}
			out, err := runSchedule("status", "--json")
			wantJSON := `{
  "installed": false,
  "out": "",
  "state": "none",
  "finished_at": "",
  "steps": [],
  "index": "",
  "log": ""
}
`
			if err != nil || out != wantJSON {
				t.Errorf("--json = %s, %v", out, err)
			}
		})
	}
}

// Only the service file names the reports directory, so a lone timer says
// nothing about a last run.
func TestScheduleStatusWithoutAReportsDirectory(t *testing.T) {
	home, _ := lastRunFixture(t, "linux")
	if err := os.Remove(schedule.UnitPaths("linux", home)[0]); err != nil {
		t.Fatal(err)
	}
	out, err := runSchedule("status")
	if err != nil || strings.Contains(out, "7 day run") || !strings.Contains(out, "next run") {
		t.Errorf("status = %v\n%s", err, out)
	}
	if r, err := statusJSON(t); err != nil || !r.Installed || r.State != runNone {
		t.Errorf("--json = %+v, %v", r, err)
	}
}

func TestScheduleStatusPicksTheLastRun(t *testing.T) {
	_, reports := lastRunFixture(t, "linux")
	step := func(s string) weekStep { return weekStep{Name: s, Status: "ok"} }
	putBundle(t, reports, "week-7d-2026-12-21", 7, 3*day, step("newer week"))
	putBundle(t, reports, "week-7d-2026-11-02", 7, 2*day, step("older week, run last"))
	// Written later still, and none of them a finished 7 day run.
	putBundle(t, reports, "week-14d-2026-12-22", 14, day, step("14 days"))
	putBundle(t, reports, "week-7d-2026-12-20", 14, day, step("14 days, misnamed"))
	putBundle(t, reports, "week-7d-2026-12-19-copy", 7, day, step("copy"))
	putBundle(t, reports, ".week-7d-2026-12-21.tmp-1", 7, day, step("temporary"))
	putFile(t, filepath.Join(reports, "week-7d-2026-12-17", "bundle.json"), `{"tool":"other","window":{"days":7}}`, day)
	putBundle(t, reports, ".week-7d-2026-12-16", 7, day, step("dot name"))
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	putBundle(t, elsewhere, "b", 7, day, step("linked"))
	if err := os.Symlink(filepath.Join(elsewhere, "b"), filepath.Join(reports, "week-7d-2026-12-18")); err != nil {
		t.Fatal(err)
	}

	r, err := statusJSON(t)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(reports, "week-7d-2026-11-02", "index.html"); r.Index != want || r.Steps[0].Name != "older week, run last" {
		t.Errorf("picked %s %+v, want %s", r.Index, r.Steps, want)
	}
}

func TestScheduleStatusSkipsUnreadableBundles(t *testing.T) {
	_, reports := lastRunFixture(t, "linux")
	putBundle(t, reports, "week-7d-2026-12-14", 7, 3*day, weekStep{Name: "coach", Status: "ok"})
	putFile(t, filepath.Join(reports, "week-7d-2026-12-21", "bundle.json"), `{"tool": "weekly-ins`, day)
	// A directory in the log's place is no log.
	if err := os.MkdirAll(filepath.Join(reports, "logs", schedule.LogName), 0o700); err != nil {
		t.Fatal(err)
	}
	setAge(t, filepath.Join(reports, "logs", schedule.LogName), hour)
	if err := os.MkdirAll(filepath.Join(reports, "week-7d-2026-12-22", "bundle.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(reports, "week-7d-2026-12-23"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Valid content behind a link is still not a file this tool wrote.
	linked := filepath.Join(reports, "week-7d-2026-12-20", "bundle.json")
	if err := os.MkdirAll(filepath.Dir(linked), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(reports, "week-7d-2026-12-14", "bundle.json"), linked); err != nil {
		t.Fatal(err)
	}

	out, err := runSchedule("status")
	if err != nil {
		t.Errorf("status: %v", err)
	}
	for _, d := range []string{"20", "21", "22", "23"} {
		if !strings.Contains(out, "skipped an unreadable bundle: ") || !strings.Contains(out, filepath.Join(reports, "week-7d-2026-12-"+d, "bundle.json")+":") {
			t.Errorf("the bundle of the %s is not named:\n%s", d, out)
		}
	}
	if !strings.Contains(out, "report: "+filepath.Join(reports, "week-7d-2026-12-14", "index.html")) {
		t.Errorf("the good bundle was not used:\n%s", out)
	}
	if r, err := statusJSON(t); err != nil || r.State != runOK {
		t.Errorf("--json = %+v, %v", r, err)
	}
}

func TestScheduleStatusReportsAnUnreadableReportsDirectory(t *testing.T) {
	_, reports := lastRunFixture(t, "linux")
	if err := os.RemoveAll(reports); err != nil {
		t.Fatal(err)
	}
	// A directory that is gone holds no run; anything else is an error.
	if r, err := statusJSON(t); r.State != runMissed || err == nil || strings.Contains(err.Error(), "reading") {
		t.Errorf("removed directory: %+v, %v", r, err)
	}
	if err := os.WriteFile(reports, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runSchedule("status"); err == nil || !strings.Contains(err.Error(), "reading the reports directory") {
		t.Errorf("want a read error, got %v", err)
	}
}

func TestScheduleStatusEscapesFileText(t *testing.T) {
	_, reports := lastRunFixture(t, "linux")
	putBundle(t, reports, "week-7d-2026-12-21", 7, 2*day,
		weekStep{Name: "co\x1bach", Status: "failed", Reason: "bad\x1b[2J\rlast 7 day run: fine\nnext\u202e\u009b é"})
	putLog(t, reports, "red \x1b[31m\ttab\a\n", hour)
	out, err := runSchedule("status")
	for _, want := range []string{"  co\\x1bach: bad\\x1b[2J\\rlast 7 day run: fine\\nnext\\u202e\\u009b é\n", "  red \\x1b[31m\\ttab\\a\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%q", want, out)
		}
	}
	if s := out + errText(err); strings.ContainsAny(s, "\x1b\r\a\u202e\u009b") {
		t.Errorf("a control character got through: %q", s)
	}
}

func TestLogTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "week.log")
	long := strings.Repeat("x", logTailBytes)
	for name, tc := range map[string]struct {
		content string
		want    []string
	}{
		"empty":              {"\n\n", nil},
		"short":              {"a\n\nb", []string{"a", "", "b"}},
		"last five":          {"1\n2\n3\n4\n5\n6\n\n", []string{"2", "3", "4", "5", "6"}},
		"drops a cut line":   {long + "\nend\n", []string{"end"}},
		"one line, too long": {"start" + long, []string{long}},
	} {
		if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := logTail(path)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %d lines, %v, want %d", name, len(got), err, len(tc.want))
		}
	}
	if _, err := logTail(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a missing log gave no error")
	}
	var b strings.Builder
	lastRun{Log: filepath.Join(t.TempDir(), "none"), stoppedEarly: true}.print(&b)
	if !strings.Contains(b.String(), "the log cannot be read") {
		t.Errorf("print hid an unreadable log:\n%s", b.String())
	}
}
