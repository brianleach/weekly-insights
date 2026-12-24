package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/auth"
	"github.com/brianleach/weekly-insights/internal/schedule"
)

// fakeScheduler stands in for launchctl and systemctl: it appends its name
// and arguments, one call per line, to FAKE_CALLS, and fails when
// FAKE_FAIL names the call.
const fakeScheduler = `#!/bin/sh
line="$(basename "$0") $*"
printf '%s\n' "$line" >> "$FAKE_CALLS"
[ "$FAKE_FAIL" = "$line" ] && { echo "fake failure" >&2; exit 5; }
case "$*" in *list-timers*) echo "NEXT LEFT UNIT"; echo "Mon 2026-12-07 07:30:00 UTC 4 days weekly-insights.timer";; esac
exit 0
`

const testBinary = "/opt/tools/bin/weekly-insights"

// scheduleFixture isolates HOME and the token store, puts the fakes first on
// PATH and pins the platform, binary and uid. It returns home and the calls
// log.
func scheduleFixture(t *testing.T, goos string, withToken bool) (home, calls string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv(auth.EnvVar, "")
	if withToken {
		t.Setenv(auth.EnvVar, "sk-ant-oat01-synthetic-token-0123456789")
	}
	bin := t.TempDir()
	for _, n := range []string{"launchctl", "systemctl"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(fakeScheduler), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	calls = filepath.Join(t.TempDir(), "calls.log")
	t.Setenv("FAKE_CALLS", calls)
	t.Setenv("FAKE_FAIL", "")

	og, ou, oe := scheduleGOOS, scheduleUID, scheduleExecutable
	t.Cleanup(func() { scheduleGOOS, scheduleUID, scheduleExecutable = og, ou, oe })
	scheduleGOOS = goos
	scheduleUID = func() int { return 501 }
	scheduleExecutable = func() (string, error) { return testBinary, nil }
	return home, calls
}

func readCalls(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func runSchedule(args ...string) (string, error) {
	var b bytes.Buffer
	err := cmdSchedule(&b, args)
	return b.String(), err
}

func TestScheduleDryRunWritesAndRunsNothing(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			home, calls := scheduleFixture(t, goos, true)
			out, err := runSchedule("install", "--weekday", "fri", "--time", "18:05")
			if err != nil {
				t.Fatalf("install: %v\n%s", err, out)
			}
			if c := readCalls(t, calls); c != "" {
				t.Errorf("dry run ran commands:\n%s", c)
			}
			entries, err := os.ReadDir(home)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("dry run wrote under HOME: %v", entries)
			}
			for _, want := range []string{"dry run", authNote, "would write " + schedule.UnitPaths(goos, home)[0],
				"would create " + filepath.Join(home, "claude-weekly-insights", "logs"),
				testBinary + " week --days 7 --out " + filepath.Join(home, "claude-weekly-insights")} {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			cmd := "systemctl --user enable --now weekly-insights.timer"
			if goos == "darwin" {
				cmd = "launchctl bootstrap gui/501 " + schedule.UnitPaths(goos, home)[0]
			}
			if !strings.Contains(out, "would run:\n") || !strings.Contains(out, cmd) {
				t.Errorf("output lacks the command %q:\n%s", cmd, out)
			}
		})
	}
}

func TestScheduleInstallWrite(t *testing.T) {
	for goos, wantCalls := range map[string]string{
		"darwin": "launchctl bootstrap gui/501 %HOME%/Library/LaunchAgents/" + schedule.Label + ".plist\n",
		"linux":  "systemctl --user daemon-reload\nsystemctl --user enable --now weekly-insights.timer\n",
	} {
		t.Run(goos, func(t *testing.T) {
			home, calls := scheduleFixture(t, goos, true)
			outDir := filepath.Join(home, "reports")
			out, err := runSchedule("install", "--out", outDir, "--write")
			if err != nil {
				t.Fatalf("install --write: %v\n%s", err, out)
			}
			if got, want := readCalls(t, calls), strings.ReplaceAll(wantCalls, "%HOME%", home); got != want {
				t.Errorf("calls:\n%s\nwant:\n%s", got, want)
			}
			for _, p := range schedule.UnitPaths(goos, home) {
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				if fi.Mode().Perm() != 0o600 {
					t.Errorf("%s mode %v, want 0600", p, fi.Mode().Perm())
				}
				b, _ := os.ReadFile(p)
				if !schedule.Recognize(string(b)) {
					t.Errorf("%s is not recognized as ours", p)
				}
			}
			fi, err := os.Stat(filepath.Join(outDir, "logs"))
			if err != nil || fi.Mode().Perm() != 0o700 {
				t.Errorf("logs dir: %v, %v", fi, err)
			}
			if !strings.Contains(out, "ok") {
				t.Errorf("no result reported:\n%s", out)
			}

			// A second install replaces the first, unloading it before loading.
			if err := os.Truncate(calls, 0); err != nil {
				t.Fatal(err)
			}
			if out, err := runSchedule("install", "--out", outDir, "--write"); err != nil {
				t.Fatalf("reinstall: %v\n%s", err, out)
			}
			unload := "systemctl --user disable --now weekly-insights.timer\n"
			if goos == "darwin" {
				unload = "launchctl bootout gui/501/" + schedule.Label + "\n"
			}
			if got, want := readCalls(t, calls), unload+strings.ReplaceAll(wantCalls, "%HOME%", home); got != want {
				t.Errorf("reinstall calls:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestScheduleInstallReportsAFailedCommand(t *testing.T) {
	_, _ = scheduleFixture(t, "linux", true)
	t.Setenv("FAKE_FAIL", "systemctl --user enable --now weekly-insights.timer")
	out, err := runSchedule("install", "--write")
	if err == nil || !strings.Contains(out, "failed") || !strings.Contains(out, "fake failure") {
		t.Errorf("want a reported failure, got %v:\n%s", err, out)
	}
}

func TestScheduleInstallRefusesWithoutToken(t *testing.T) {
	home, calls := scheduleFixture(t, "linux", false)
	out, err := runSchedule("install", "--write")
	if err == nil || !strings.Contains(err.Error(), "weekly-insights auth") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("want a refusal naming auth and --force, got %v", err)
	}
	if readCalls(t, calls) != "" || out != "" {
		t.Errorf("refusal still acted: %q", out)
	}
	if _, err := os.Stat(schedule.UnitPaths("linux", home)[0]); !os.IsNotExist(err) {
		t.Errorf("unit written despite the refusal: %v", err)
	}
	out, err = runSchedule("install", "--write", "--force")
	if err != nil {
		t.Fatalf("--force: %v\n%s", err, out)
	}
	if !strings.Contains(out, "installing anyway (--force)") {
		t.Errorf("--force did not say so:\n%s", out)
	}
	if _, err := os.Stat(schedule.UnitPaths("linux", home)[1]); err != nil {
		t.Errorf("--force did not install: %v", err)
	}
}

func TestScheduleInstallRefusesAForeignFile(t *testing.T) {
	home, calls := scheduleFixture(t, "linux", true)
	p := schedule.UnitPaths("linux", home)[1]
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("[Timer]\nOnCalendar=daily\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runSchedule("install", "--write"); err == nil || !strings.Contains(err.Error(), "not written by weekly-insights") {
		t.Fatalf("want a refusal, got %v", err)
	}
	if readCalls(t, calls) != "" {
		t.Error("ran commands despite refusing")
	}
}

func TestScheduleValidation(t *testing.T) {
	_, calls := scheduleFixture(t, "linux", true)
	for _, args := range [][]string{
		{"install", "--weekday", "someday"},
		{"install", "--time", "7:30"},
		{"install", "--time", "24:00"},
		{"install", "extra"},
		{"bogus"},
		{},
	} {
		if _, err := runSchedule(args...); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
	if readCalls(t, calls) != "" {
		t.Error("a rejected command ran something")
	}
}

func TestScheduleUninstallRemovesOnlyOurs(t *testing.T) {
	home, calls := scheduleFixture(t, "linux", true)
	if out, err := runSchedule("install", "--write"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	paths := schedule.UnitPaths("linux", home)
	// Someone replaced the timer with their own; it must survive.
	foreign := "[Timer]\nOnCalendar=daily\n"
	if err := os.WriteFile(paths[1], []byte(foreign), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(calls, 0); err != nil {
		t.Fatal(err)
	}

	out, err := runSchedule("uninstall")
	if err != nil {
		t.Fatalf("dry uninstall: %v", err)
	}
	if readCalls(t, calls) != "" || !strings.Contains(out, "would remove "+paths[0]) {
		t.Errorf("dry uninstall acted or did not say what it would remove:\n%s", out)
	}
	if _, err := os.Stat(paths[0]); err != nil {
		t.Errorf("dry uninstall removed the service: %v", err)
	}

	out, err = runSchedule("uninstall", "--write")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(paths[0]); !os.IsNotExist(err) {
		t.Errorf("service still present: %v", err)
	}
	if b, err := os.ReadFile(paths[1]); err != nil || string(b) != foreign {
		t.Errorf("foreign timer touched: %q, %v", b, err)
	}
	if !strings.Contains(out, "left alone") {
		t.Errorf("uninstall did not report the file it left:\n%s", out)
	}
	want := "systemctl --user disable --now weekly-insights.timer\nsystemctl --user daemon-reload\n"
	if got := readCalls(t, calls); got != want {
		t.Errorf("calls:\n%s\nwant:\n%s", got, want)
	}

	// Nothing of ours left: a further uninstall does nothing.
	if err := os.Truncate(calls, 0); err != nil {
		t.Fatal(err)
	}
	if out, err := runSchedule("uninstall", "--write"); err != nil || !strings.Contains(out, "nothing to uninstall") {
		t.Errorf("second uninstall: %v\n%s", err, out)
	}
	if readCalls(t, calls) != "" {
		t.Error("second uninstall ran commands")
	}
}

func TestScheduleStatus(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			_, _ = scheduleFixture(t, goos, true)
			out, err := runSchedule("status")
			if err != nil || !strings.Contains(out, "not installed") {
				t.Fatalf("status before install: %v\n%s", err, out)
			}
			if out, err := runSchedule("install", "--write"); err != nil {
				t.Fatalf("install: %v\n%s", err, out)
			}
			out, err = runSchedule("status")
			if err != nil || !strings.Contains(out, "runs the current binary "+testBinary) {
				t.Fatalf("status: %v\n%s", err, out)
			}
			next := "Mon 2026-12-07 07:30:00"
			if goos == "darwin" {
				next = "launchd: loaded"
			}
			if !strings.Contains(out, next) {
				t.Errorf("status lacks %q:\n%s", next, out)
			}

			// The binary moved since install: status must say the unit is stale.
			scheduleExecutable = func() (string, error) { return "/usr/local/bin/weekly-insights", nil }
			out, err = runSchedule("status")
			if err == nil || !strings.Contains(out, "runs "+testBinary+", not the current binary /usr/local/bin/weekly-insights") {
				t.Errorf("stale binary not reported: %v\n%s", err, out)
			}
		})
	}
}

func TestScheduleUnsupportedPlatform(t *testing.T) {
	_, calls := scheduleFixture(t, "windows", true)
	_, err := runSchedule("install", "--write")
	if err == nil || !strings.Contains(err.Error(), "not supported on windows") {
		t.Errorf("want unsupported, got %v", err)
	}
	if readCalls(t, calls) != "" {
		t.Error("ran commands on an unsupported platform")
	}
}

func TestShowArgv(t *testing.T) {
	got := showArgv([]string{"/bin/x", "week", "--out", "/a b/it's"})
	if want := `/bin/x week --out '/a b/it'\''s'`; got != want {
		t.Errorf("showArgv = %s, want %s", got, want)
	}
}

func TestScheduleExecutableResolvesTheRunningBinary(t *testing.T) {
	p, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}

	got, err := scheduleExecutable()
	if err != nil {
		t.Fatalf("scheduleExecutable: %v", err)
	}
	if got != want {
		t.Errorf("scheduleExecutable = %q, want %q", got, want)
	}
	if !filepath.IsAbs(got) {
		t.Errorf("scheduleExecutable = %q, want an absolute path", got)
	}
	fi, err := os.Stat(got)
	if err != nil {
		t.Fatalf("stat %q: %v", got, err)
	}
	if !fi.Mode().IsRegular() {
		t.Errorf("%q mode %v, want a regular file", got, fi.Mode())
	}
}

func TestScheduleInstallReportsAnUnlocatableBinary(t *testing.T) {
	_, calls := scheduleFixture(t, "linux", true)
	scheduleExecutable = func() (string, error) { return "", os.ErrNotExist }

	out, err := runSchedule("install")
	if err == nil || err.Error() != "locating this binary: "+os.ErrNotExist.Error() {
		t.Fatalf("want a locate failure, got %v\n%s", err, out)
	}
	if out != "" || readCalls(t, calls) != "" {
		t.Errorf("acted despite the failure: %q", out)
	}
}

func TestScheduleUninstallRejectsBadArgs(t *testing.T) {
	home, calls := scheduleFixture(t, "linux", true)
	if out, err := runSchedule("install", "--write"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if err := os.Truncate(calls, 0); err != nil {
		t.Fatal(err)
	}

	out, err := runSchedule("uninstall", "--bogus")
	if err == nil || !strings.Contains(err.Error(), "not defined") {
		t.Errorf("want a flag parse error, got %v", err)
	}
	if out != "" {
		t.Errorf("rejected uninstall wrote output: %q", out)
	}

	out, err = runSchedule("uninstall", "extra")
	if err == nil || err.Error() != scheduleUsage {
		t.Errorf("want the usage error, got %v", err)
	}
	if out != "" {
		t.Errorf("rejected uninstall wrote output: %q", out)
	}

	if c := readCalls(t, calls); c != "" {
		t.Errorf("rejected uninstall ran commands:\n%s", c)
	}
	for _, p := range schedule.UnitPaths("linux", home) {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("rejected uninstall removed %s: %v", p, err)
		}
	}
}

func TestScheduleStatusFlagAndBinaryErrors(t *testing.T) {
	_, calls := scheduleFixture(t, "linux", true)

	out, err := runSchedule("status", "--bogus")
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("want a flag parse error naming the flag, got %v\n%s", err, out)
	}
	if out != "" {
		t.Errorf("rejected status still printed: %q", out)
	}

	scheduleExecutable = func() (string, error) { return "", os.ErrNotExist }
	out, err = runSchedule("status")
	if want := "locating this binary: " + os.ErrNotExist.Error(); err == nil || err.Error() != want {
		t.Errorf("want %q, got %v\n%s", want, err, out)
	}
	if out != "" {
		t.Errorf("status printed before locating the binary: %q", out)
	}
	if readCalls(t, calls) != "" {
		t.Error("a failed status ran commands")
	}
}

func TestScheduleFailsWhenHomeIsUnknown(t *testing.T) {
	_, calls := scheduleFixture(t, "linux", true)
	// With no HOME there is nowhere to read or write unit files.
	t.Setenv("HOME", "")
	out, err := runSchedule("status")
	if err == nil || !strings.Contains(err.Error(), "HOME") {
		t.Fatalf("want the home lookup error, got %v\n%s", err, out)
	}
	if out != "" {
		t.Errorf("reported something without a home: %q", out)
	}
	if readCalls(t, calls) != "" {
		t.Error("ran commands without a home")
	}
}

func TestScheduleInstallRejectsAnUnknownFlag(t *testing.T) {
	home, calls := scheduleFixture(t, "linux", true)

	out, err := runSchedule("install", "--bogus", "--write")
	if err == nil || !strings.Contains(err.Error(), "bogus") || !strings.Contains(err.Error(), "not defined") {
		t.Fatalf("want a flag parse error naming the flag, got %v\n%s", err, out)
	}
	if out != "" {
		t.Errorf("rejected install printed: %q", out)
	}
	if c := readCalls(t, calls); c != "" {
		t.Errorf("rejected install ran commands:\n%s", c)
	}
	if _, err := os.Stat(schedule.UnitPaths("linux", home)[0]); !os.IsNotExist(err) {
		t.Errorf("rejected install wrote a unit file: %v", err)
	}
}

func TestScheduleInstallFailsWhenTheOutPathCannotBeResolved(t *testing.T) {
	// filepath.Abs fails only when the working directory cannot be read.
	if runtime.GOOS == "darwin" {
		t.Skip("macOS resolves the path of a deleted working directory, so filepath.Abs cannot fail")
	}
	home, calls := scheduleFixture(t, "linux", true)
	// A relative --out needs the working directory to make absolute; remove it.
	gone := t.TempDir()
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	out, err := runSchedule("install", "--out", "reports", "--write")
	if err == nil || !os.IsNotExist(err) {
		t.Fatalf("want a not-exist error resolving --out, got %v\n%s", err, out)
	}
	if out != "" || readCalls(t, calls) != "" {
		t.Errorf("acted despite the failure: %q", out)
	}
	if _, err := os.Stat(schedule.UnitPaths("linux", home)[0]); !os.IsNotExist(err) {
		t.Errorf("unit written despite the failure: %v", err)
	}
}

func TestScheduleStatusJSONReportsAWriteFailure(t *testing.T) {
	scheduleFixture(t, "linux", true)
	// A closed file fails every write, so the JSON cannot be delivered.
	f, err := os.Create(filepath.Join(t.TempDir(), "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if err := cmdSchedule(f, []string{"status", "--json"}); err == nil ||
		!strings.Contains(err.Error(), os.ErrClosed.Error()) {
		t.Fatalf("want the write failure, got %v", err)
	}
}
