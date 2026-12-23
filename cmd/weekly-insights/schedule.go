package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/auth"
	"github.com/brianleach/weekly-insights/internal/safeio"
	"github.com/brianleach/weekly-insights/internal/schedule"
)

// Seams for tests: the platform, the running binary and the user id decide
// what is rendered and which commands run, and the clock decides whether a
// run was missed.
var (
	scheduleGOOS       = runtime.GOOS
	scheduleUID        = os.Getuid
	scheduleNow        = time.Now
	scheduleExecutable = func() (string, error) {
		p, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(p)
	}
)

const scheduleUsage = "usage: weekly-insights schedule install [--weekday mon] [--time 07:30] [--out DIR] [--write] [--force]\n" +
	"       weekly-insights schedule uninstall [--write]\n" +
	"       weekly-insights schedule status [--json]"

// authNote is printed by every install: a scheduled job cannot log in.
const authNote = "the scheduled run has no interactive login, so it needs the stored token " +
	"(weekly-insights auth --check)"

// cmdSchedule installs, removes or reports the weekly user timer. Install and
// uninstall are dry runs unless --write is given.
func cmdSchedule(w io.Writer, args []string) error {
	if !schedule.Supported(scheduleGOOS) {
		return fmt.Errorf("scheduling is not supported on %s (see README, Platform support)", scheduleGOOS)
	}
	if len(args) == 0 {
		return errors.New(scheduleUsage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	switch args[0] {
	case "install":
		return scheduleInstall(w, home, args[1:])
	case "uninstall":
		return scheduleUninstall(w, home, args[1:])
	case "status":
		return scheduleStatus(w, home, args[1:])
	}
	return errors.New(scheduleUsage)
}

func scheduleInstall(w io.Writer, home string, args []string) error {
	fs := flag.NewFlagSet("schedule install", flag.ContinueOnError)
	weekday := fs.String("weekday", "mon", "day of the week to run: mon .. sun")
	at := fs.String("time", "07:30", "local time to run, HH:MM on a 24 hour clock")
	out := fs.String("out", "", "reports directory the run writes to (default ~/claude-weekly-insights)")
	write := fs.Bool("write", false, "write the unit files and load them; without it nothing is written or run")
	force := fs.Bool("force", false, "install even when no stored token is found")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(scheduleUsage)
	}
	if *out == "" {
		*out = filepath.Join(home, "claude-weekly-insights")
	}
	abs, err := filepath.Abs(*out)
	if err != nil {
		return err
	}
	bin, err := scheduleExecutable()
	if err != nil {
		return fmt.Errorf("locating this binary: %w", err)
	}
	spec := schedule.Spec{Binary: bin, Out: abs, Weekday: *weekday, Time: *at, Path: os.Getenv("PATH")}
	files, err := schedule.Files(scheduleGOOS, home, spec)
	if err != nil {
		return err
	}

	_, src := auth.Resolve()
	switch {
	case src == auth.SourceNone && !*force:
		return fmt.Errorf("no token found: %s; run \"weekly-insights auth\" first, or pass --force to install anyway", authNote)
	case src == auth.SourceNone:
		fmt.Fprintf(w, "auth: %s; none found, installing anyway (--force)\n", authNote)
	case src == auth.SourceEnv:
		fmt.Fprintf(w, "auth: %s; the token found is only in %s, which the job will not see, so store it with \"weekly-insights auth\"\n", authNote, auth.EnvVar)
	default:
		fmt.Fprintf(w, "auth: %s; token available (%s)\n", authNote, src)
	}

	replacing := false
	for _, f := range files {
		content, exists, err := schedule.ReadUnit(f.Path)
		if err != nil {
			return err
		}
		if exists && !schedule.Recognize(content) {
			return fmt.Errorf("%s exists and was not written by weekly-insights; move it aside first", f.Path)
		}
		replacing = replacing || exists
	}

	if !*write {
		fmt.Fprintln(w, "dry run: nothing is written or run; add --write to install")
	}
	fmt.Fprintf(w, "runs: %s every %s at %s, logging to %s\n", showArgv(spec.Args()),
		*weekday, *at, filepath.Join(spec.LogDir(), schedule.LogName))
	uid := scheduleUID()
	var cmds [][]string
	if replacing {
		cmds = append(cmds, schedule.UnloadCommands(scheduleGOOS, uid)...)
	}
	cmds = append(cmds, schedule.InstallCommands(scheduleGOOS, uid, home)...)

	if !*write {
		fmt.Fprintf(w, "would create %s (0700)\n", spec.LogDir())
		for _, f := range files {
			fmt.Fprintf(w, "would write %s (0600):\n%s", f.Path, f.Content)
		}
		fmt.Fprintln(w, "would run:")
		for _, c := range cmds {
			fmt.Fprintf(w, "  %s\n", showArgv(c))
		}
		return nil
	}

	if err := os.MkdirAll(spec.LogDir(), 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", spec.LogDir(), err)
	}
	fmt.Fprintf(w, "created %s (0700)\n", spec.LogDir())
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
			return fmt.Errorf("creating %s: %w", filepath.Dir(f.Path), err)
		}
		if err := safeio.WriteFile(f.Path, []byte(f.Content), 0o600); err != nil {
			return fmt.Errorf("writing %s: %w", f.Path, err)
		}
		fmt.Fprintf(w, "wrote %s (0600)\n", f.Path)
	}
	// Unloading a schedule that is not loaded fails harmlessly, so only the
	// install commands count toward the exit status.
	unload := 0
	if replacing {
		unload = len(schedule.UnloadCommands(scheduleGOOS, uid))
	}
	failed := 0
	for i, c := range cmds {
		if !runReport(w, c) && i >= unload {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d command(s) failed; the unit files are written, so rerun them by hand or run \"weekly-insights schedule uninstall --write\"", failed)
	}
	return nil
}

func scheduleUninstall(w io.Writer, home string, args []string) error {
	fs := flag.NewFlagSet("schedule uninstall", flag.ContinueOnError)
	write := fs.Bool("write", false, "unload and remove the unit files; without it nothing is removed or run")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(scheduleUsage)
	}
	var ours []string
	for _, p := range schedule.UnitPaths(scheduleGOOS, home) {
		content, exists, err := schedule.ReadUnit(p)
		switch {
		case err != nil:
			return err
		case !exists:
			fmt.Fprintf(w, "%s: not present\n", p)
		case !schedule.Recognize(content):
			fmt.Fprintf(w, "%s: left alone, not written by weekly-insights\n", p)
		default:
			ours = append(ours, p)
		}
	}
	if len(ours) == 0 {
		fmt.Fprintln(w, "nothing to uninstall")
		return nil
	}
	uid := scheduleUID()
	if !*write {
		fmt.Fprintln(w, "dry run: nothing is removed or run; add --write to uninstall")
		fmt.Fprintln(w, "would run:")
		for _, c := range schedule.UnloadCommands(scheduleGOOS, uid) {
			fmt.Fprintf(w, "  %s\n", showArgv(c))
		}
		for _, p := range ours {
			fmt.Fprintf(w, "would remove %s\n", p)
		}
		for _, c := range schedule.AfterRemoveCommands(scheduleGOOS) {
			fmt.Fprintf(w, "would run: %s\n", showArgv(c))
		}
		return nil
	}
	// A schedule that was never loaded fails to unload; the files still go.
	for _, c := range schedule.UnloadCommands(scheduleGOOS, uid) {
		runReport(w, c)
	}
	for _, p := range ours {
		if err := os.Remove(p); err != nil {
			return err
		}
		fmt.Fprintf(w, "removed %s\n", p)
	}
	failed := 0
	for _, c := range schedule.AfterRemoveCommands(scheduleGOOS) {
		if !runReport(w, c) {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d command(s) failed", failed)
	}
	return nil
}

// scheduleStatus reports what is installed and how the last run went. It
// only reads. With --json the last run's record is all it prints.
func scheduleStatus(stdout io.Writer, home string, args []string) error {
	fs := flag.NewFlagSet("schedule status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the last run as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	bin, err := scheduleExecutable()
	if err != nil {
		return fmt.Errorf("locating this binary: %w", err)
	}
	w, notes := stdout, stdout
	if *asJSON {
		w, notes = io.Discard, os.Stderr
	}
	installed, stale := false, false
	reports, unit := "", ""
	for _, p := range schedule.UnitPaths(scheduleGOOS, home) {
		content, exists, err := schedule.ReadUnit(p)
		switch {
		case err != nil:
			return err
		case !exists:
			fmt.Fprintf(w, "%s: not installed\n", p)
			continue
		case !schedule.Recognize(content):
			fmt.Fprintf(w, "%s: exists, not written by weekly-insights\n", p)
			continue
		}
		installed = true
		if out := schedule.Out(content); out != "" {
			reports, unit = out, p
		}
		switch got := schedule.Binary(content); {
		case got == "":
			fmt.Fprintf(w, "%s: installed\n", p)
		case got == bin:
			fmt.Fprintf(w, "%s: installed, runs the current binary %s\n", p, bin)
		default:
			stale = true
			fmt.Fprintf(w, "%s: installed, but runs %s, not the current binary %s; run \"weekly-insights schedule install --write\" again\n", p, got, bin)
		}
	}
	if installed && !*asJSON {
		c := schedule.StatusCommand(scheduleGOOS, scheduleUID())
		outb, err := exec.Command(c[0], c[1:]...).CombinedOutput()
		if scheduleGOOS == "darwin" {
			state := "loaded"
			if err != nil {
				state = "not loaded"
			}
			fmt.Fprintf(w, "launchd: %s; launchd reports no next run for a weekly calendar interval\n", state)
		} else if err != nil {
			fmt.Fprintf(w, "%s: %v\n", showArgv(c), err)
		} else {
			fmt.Fprintf(w, "next run (%s):\n%s", showArgv(c), outb)
		}
	}

	run := lastRun{Installed: installed, State: runNone, Steps: []weekStep{}}
	var problems []string
	if reports != "" {
		if run, problems, err = readLastRun(notes, reports, unit, scheduleNow()); err != nil {
			return err
		}
		run.print(w)
	}
	if *asJSON {
		b, err := marshalIndent(run)
		if err != nil {
			return err
		}
		if _, err := stdout.Write(append(b, '\n')); err != nil {
			return err
		}
	}
	if stale {
		problems = append([]string{"the schedule runs a binary other than this one"}, problems...)
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// runReport runs one command with no shell and reports how it went.
func runReport(w io.Writer, c []string) bool {
	out, err := exec.Command(c[0], c[1:]...).CombinedOutput()
	if err != nil {
		fmt.Fprintf(w, "ran %s: failed: %v\n", showArgv(c), err)
		if s := strings.TrimSpace(string(out)); s != "" {
			fmt.Fprintf(w, "  %s\n", strings.ReplaceAll(s, "\n", "\n  "))
		}
		return false
	}
	fmt.Fprintf(w, "ran %s: ok\n", showArgv(c))
	return true
}

var plainArg = regexp.MustCompile(`^[A-Za-z0-9_./:=@%+,-]+$`)

// showArgv prints a command line for a person to read or paste, quoting any
// argument a shell would split or expand.
func showArgv(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if plainArg.MatchString(a) {
			parts[i] = a
		} else {
			parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(parts, " ")
}
