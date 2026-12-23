package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/brianleach/weekly-insights/internal/schedule"
)

const (
	// missedAfter is a weekly run's interval plus a day of grace.
	missedAfter = 8 * 24 * time.Hour
	// logGrace covers the lines a run logs after it writes its bundle.
	logGrace = time.Hour
	// clockGrace is how far ahead of the clock a finish time may be.
	clockGrace = 5 * time.Minute
	// logTailBytes and logTailLines bound what status reads and shows of the log.
	logTailBytes = 64 << 10
	logTailLines = 5
)

// The states of the last run. When several hold, the first of stopped early,
// missed and failed is the state; the exit reason names them all. A finish time
// in the future counts as failed.
const (
	runOK           = "ok"
	runFailed       = "failed"
	runStoppedEarly = "stopped_early"
	runMissed       = "missed"
	runNone         = "none"
)

// lastRun is schedule status --json. FinishedAt, Steps and Index describe the
// newest finished 7 day run, whatever State says happened after it.
type lastRun struct {
	Installed  bool       `json:"installed"`
	Out        string     `json:"out"`
	State      string     `json:"state"`
	FinishedAt string     `json:"finished_at"` // RFC 3339, "" when no run has finished
	Steps      []weekStep `json:"steps"`
	Index      string     `json:"index"`
	Log        string     `json:"log"` // "" when there is no log

	finished     time.Time
	stoppedEarly bool
	missed       string // why a run counts as missed, "" when none was
	inFuture     bool   // the finish time is ahead of the clock, so it proves nothing
}

// bundleName matches the finished bundles of scheduled runs. A bundle being
// written, or replaced, has a name that starts with a dot.
var bundleName = regexp.MustCompile(fmt.Sprintf(`^week-%dd-\d{4}-\d{2}-\d{2}$`, schedule.Days))

// readLastRun works out from the reports directory how the last 7 day run
// went. unit is the installed unit file that names the directory: its age
// says whether a first run is overdue. It returns one line per problem, for
// the exit status, and names each bundle it cannot read on notes.
func readLastRun(notes io.Writer, out, unit string, now time.Time) (lastRun, []string, error) {
	r := lastRun{Installed: true, Out: out, State: runNone, Steps: []weekStep{}}
	entries, err := os.ReadDir(out)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return r, nil, fmt.Errorf("reading the reports directory: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() || !bundleName.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(out, e.Name())
		m, at, err := loadBundle(filepath.Join(dir, "bundle.json"))
		if err != nil {
			fmt.Fprintf(notes, "skipped an unreadable bundle: %s\n", visible(err.Error()))
			continue
		}
		if m.Tool != "weekly-insights" || m.Window.Days != schedule.Days || !at.After(r.finished) {
			continue
		}
		r.finished, r.FinishedAt = at, at.UTC().Format(time.RFC3339)
		r.Steps, r.Index = append([]weekStep{}, m.Steps...), filepath.Join(dir, "index.html")
	}

	log := filepath.Join(out, "logs", schedule.LogName)
	if fi, err := os.Stat(log); err == nil && fi.Mode().IsRegular() {
		r.Log = log
		r.stoppedEarly = r.finished.IsZero() || fi.ModTime().Sub(r.finished) > logGrace
	}

	// A schedule installed since then has not had its first turn yet, however
	// old the reports it found are.
	fi, err := os.Stat(unit)
	if err != nil {
		return r, nil, err
	}
	if installed := now.Sub(fi.ModTime()); installed > missedAfter {
		if r.finished.IsZero() {
			r.missed = fmt.Sprintf("the schedule was installed %d days ago", wholeDays(installed))
		} else if age := now.Sub(r.finished); age > missedAfter {
			r.missed = fmt.Sprintf("the last 7 day run was %d days ago", wholeDays(age))
		}
	}
	r.inFuture = r.finished.Sub(now) > clockGrace

	var problems []string
	if !r.finished.IsZero() {
		r.State = runOK
	}
	if failed := r.failed(); len(failed) > 0 {
		r.State = runFailed
		names := make([]string, len(failed))
		for i, s := range failed {
			names[i] = visible(s.Name)
		}
		problems = append(problems, fmt.Sprintf("%d step(s) of the last 7 day run failed: %s", len(names), strings.Join(names, ", ")))
	}
	if r.inFuture {
		r.State = runFailed
		problems = append(problems, "the last 7 day run is dated in the future")
	}
	if r.missed != "" {
		r.State = runMissed
		problems = append(problems, "a weekly run was missed: "+r.missed)
	}
	if r.stoppedEarly {
		r.State = runStoppedEarly
		problems = append(problems, "a later run left no report")
	}
	return r, problems, nil
}

func wholeDays(d time.Duration) int { return int(d / (24 * time.Hour)) }

// loadBundle reads one bundle.json and when it was written.
func loadBundle(path string) (weekBundle, time.Time, error) {
	var m weekBundle
	fi, err := os.Lstat(path)
	if err != nil {
		return m, time.Time{}, err
	}
	// Opening a named pipe would wait for a writer.
	if !fi.Mode().IsRegular() {
		return m, time.Time{}, fmt.Errorf("%s: not a regular file", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return m, time.Time{}, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, time.Time{}, fmt.Errorf("%s: %w", path, err)
	}
	return m, fi.ModTime(), nil
}

func (r lastRun) count(status string) int {
	n := 0
	for _, s := range r.Steps {
		if s.Status == status {
			n++
		}
	}
	return n
}

func (r lastRun) failed() []weekStep {
	var out []weekStep
	for _, s := range r.Steps {
		if s.Status == "failed" {
			out = append(out, s)
		}
	}
	return out
}

// print is the text form. A run made by hand writes the same bundle, so it
// never calls the run scheduled.
func (r lastRun) print(w io.Writer) {
	if r.finished.IsZero() {
		fmt.Fprintf(w, "no %d day run has finished yet\n", schedule.Days)
	} else {
		fmt.Fprintf(w, "last %d day run: finished %s, %d ok, %d skipped, %d failed\n", schedule.Days,
			r.finished.Local().Format("2006-01-02 15:04"), r.count("ok"), r.count("skipped"), r.count("failed"))
		for _, s := range r.failed() {
			fmt.Fprintf(w, "  %s: %s\n", visible(s.Name), visible(s.Reason))
		}
		fmt.Fprintf(w, "report: %s\n", visible(r.Index))
	}
	if r.inFuture {
		fmt.Fprintln(w, "that finish time is in the future: check this computer's clock and the date of bundle.json")
	}
	if r.Log != "" {
		fmt.Fprintf(w, "log: %s\n", visible(r.Log))
	}
	if r.missed != "" {
		fmt.Fprintf(w, "a weekly run was missed: %s\n", r.missed)
	}
	if !r.stoppedEarly {
		return
	}
	fmt.Fprintln(w, "a later run wrote to the log and left no report: it is still running or stopped early")
	lines, err := logTail(r.Log)
	if err != nil {
		fmt.Fprintf(w, "  the log cannot be read: %s\n", visible(err.Error()))
	}
	for _, l := range lines {
		fmt.Fprintf(w, "  %s\n", visible(l))
	}
}

// logTail is the last lines of the log, from its last logTailBytes only.
func logTail(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(0, fi.Size()-logTailBytes)
	b, err := io.ReadAll(io.NewSectionReader(f, off, logTailBytes))
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(string(b), "\r\n")
	if text == "" {
		return nil, nil
	}
	lines := strings.Split(text, "\n")
	if off > 0 && len(lines) > 1 {
		lines = lines[1:] // most likely cut in the middle
	}
	return lines[max(0, len(lines)-logTailLines):], nil
}

// visible escapes everything but printable text, so nothing read from a file
// can move the cursor, recolor the terminal or fake another line.
func visible(s string) string {
	var b strings.Builder
	for _, c := range s {
		if unicode.IsPrint(c) {
			b.WriteRune(c)
		} else {
			q := strconv.QuoteRuneToASCII(c)
			b.WriteString(q[1 : len(q)-1])
		}
	}
	return b.String()
}
