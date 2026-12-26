package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
)

const (
	trackUsage   = "usage: weekly-insights coach track --line \"text\" --for NAME [--since YYYY-MM-DD] [--project DIR] [--claude-dir DIR] [--write]\ncoach track --list names the problems a line can be tracked for"
	untrackUsage = "usage: weekly-insights coach untrack <id> [--project DIR] [--write]"
)

// cmdCoachTrack is `coach track`: a line the person wrote in a CLAUDE.md is
// measured like a fix. It is a dry run unless --write is given, and then writes
// a line to tracked.jsonl and never the CLAUDE.md it reads.
func cmdCoachTrack(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach track", flag.ContinueOnError)
	var cf commonFlags
	fs.StringVar(&cf.config, "config", "", "path to a JSON config file")
	fs.StringVar(&cf.root, "root", "", "override the usage-data directory (for testing)")
	list := fs.Bool("list", false, "print the problems a line can be tracked for")
	line := fs.String("line", "", "the line as it stands in CLAUDE.md")
	forName := fs.String("for", "", "the problem it is for, from --list")
	since := fs.String("since", "", "the day you added the line, YYYY-MM-DD in UTC (default: measuring starts now)")
	write := fs.Bool("write", false, "track the line; without it nothing is written")
	claudeDir := fs.String("claude-dir", "", "Claude config directory (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	projectFlag := fs.String("project", "", "track a line of DIR/CLAUDE.md, judged from DIR's sessions only")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := checkProjectFlag(fs); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q: put the line in quotes\n%s", fs.Arg(0), trackUsage)
	}
	if *list {
		_, err := io.WriteString(w, coach.ProblemsText())
		return err
	}
	if *line == "" || *forName == "" {
		return errors.New(trackUsage)
	}
	p, o, err := cf.resolve()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	opt := coach.Options{
		ClaudeDir:  resolveClaudeDir(*claudeDir, home),
		ReportsDir: filepath.Join(home, "claude-weekly-insights"),
		Write:      *write,
		Now:        time.Now().UTC(),
	}
	if *projectFlag != "" {
		if opt.Project, err = projectDir(*projectFlag, opt.ClaudeDir); err != nil {
			return err
		}
	}
	return trackLine(w, fs, p, o.Config, opt, *line, *forName, *since)
}

// trackLine finds the line, counts its baseline and, with opt.Write, records it.
// The commands it prints read the same files as this one, by the flags of fs.
func trackLine(w io.Writer, fs *flag.FlagSet, p store.Paths, cfg store.Config, opt coach.Options, line, forName, since string) error {
	problem, err := coach.FindProblem(forName)
	if err != nil {
		return err
	}
	from := opt.Now
	if since != "" {
		if from, err = time.Parse("2006-01-02", since); err != nil {
			return fmt.Errorf("--since %q is not a day as YYYY-MM-DD", since)
		}
		if from.After(opt.Now) {
			return fmt.Errorf("--since %s is after today", since)
		}
	}
	rec, err := coach.NewTracked(line, problem, from, opt)
	if err != nil {
		return err
	}
	snaps, err := snapshot.List(p)
	if err != nil {
		return err
	}
	week, ok := coach.WeekBefore(snaps, from, opt.Project != "")
	if !ok {
		return fmt.Errorf("refusing to track the line: no saved week ended before %s, so there is nothing to compare with", from.Format("2006-01-02"))
	}
	saved, calls := week, savedCalls(p, cfg)
	if opt.Project != "" {
		win := projectWindows{p: p, cfg: cfg, sel: loadedOnce(p), built: map[string]builtWindow{}}
		was, err := win.sel(savedWindow(saved, cfg))
		if err != nil {
			return err
		}
		if gone := goneSessions(saved, was); gone > 0 {
			return fmt.Errorf("refusing to track the line: %d of the %d sessions saved for the week that ended %s are gone, transcript and metadata, and some may be of this project, so this week cannot be used",
				gone, saved.Sessions.Substantive, saved.Window.Label)
		}
		calls = win.calls
		day, err := time.Parse("2006-01-02", week.Window.Label)
		if err != nil {
			return err
		}
		if week, err = win.build(rec, day.Add(24*time.Hour-time.Second)); err != nil {
			return err
		}
	}
	err = rec.SetBaseline(week, calls)
	if errors.Is(err, coach.ErrNoFacets) {
		return fmt.Errorf("refusing to track the line: %w; %s", err, fillFacets(fs, p, cfg, opt.Project, saved, opt.Now))
	}
	if err != nil {
		return fmt.Errorf("refusing to track the line: %w", err)
	}
	if opt.Write {
		// Counting takes a while: the line may be edited or gone by now.
		if _, err := coach.NewTracked(line, problem, from, opt); err != nil {
			return err
		}
		if err := coach.SaveTracked(opt.ReportsDir, rec); err != nil {
			return err
		}
	}
	count, happened := rec.BaselineText()
	fmt.Fprintf(w, "%s  %s\n", rec.ID, rec.Target)
	fmt.Fprintf(w, "your line: %s\n", coach.Printable(rec.Change))
	fmt.Fprintf(w, "for:       %s, Claude %s (%s)\n", coach.Printable(rec.Title), coach.Printable(problem.Words), rec.Rule)
	fmt.Fprintf(w, "baseline:  the week that ended %s, %s\n", rec.Label, count)
	if since != "" {
		fmt.Fprintf(w, "measured:  in the whole weeks from %s on\n", since)
	} else {
		fmt.Fprintln(w, "measured:  in the whole weeks from now on, since no --since says when you added the line")
	}
	if !happened {
		fmt.Fprintln(w, "it did not happen in the baseline week, so the line can hold or regress but never be stuck")
	}
	if opt.Write {
		fmt.Fprintln(w, "tracked: recorded in tracked.jsonl; CLAUDE.md was not changed")
		fmt.Fprintln(w, "for its verdict, since week gives none: weekly-insights coach check"+scopeFlag(opt.Project)+givenFlags(fs, "config", "root", "claude-dir"))
	} else {
		fmt.Fprintln(w, "dry run: nothing was written; add --write to track it")
	}
	return nil
}

// cmdCoachUntrack is `coach untrack <id>`, a dry run unless --write is given. It
// opens no CLAUDE.md.
func cmdCoachUntrack(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach untrack", flag.ContinueOnError)
	write := fs.Bool("write", false, "stop tracking the line; without it nothing is written")
	projectFlag := fs.String("project", "", "stop tracking a line of DIR/CLAUDE.md")
	var ids []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		ids = append(ids, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if err := checkProjectFlag(fs); err != nil {
		return err
	}
	if len(ids) != 1 {
		return errors.New(untrackUsage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	opt := coach.Options{ReportsDir: filepath.Join(home, "claude-weekly-insights"), Write: *write}
	if *projectFlag != "" {
		if opt.Project, err = projectDir(*projectFlag, resolveClaudeDir("", home)); err != nil {
			return err
		}
	}
	rec, err := coach.Untrack(ids[0], opt)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%s  %s\nyour line: %s\n", rec.ID, coach.Printable(rec.Target), strings.TrimSpace(coach.Printable(rec.Change)))
	if *write {
		fmt.Fprintln(w, "not tracked any more; CLAUDE.md was not changed")
	} else {
		fmt.Fprintln(w, "dry run: nothing was written; add --write to stop tracking it")
	}
	return nil
}
