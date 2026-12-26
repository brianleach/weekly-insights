package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// minRankedSessions is how many substantive sessions with a readable
// transcript a project needs before its failure rate is ranked, and any window
// of it before it has a rate: one bad session is not a pattern.
const minRankedSessions = 3

// projectsReport is what coach --projects prints with --json.
type projectsReport struct {
	Window   snapshot.Window    `json:"window"`
	Projects []coach.ProjectRow `json:"projects"`
	Outside  []outsideSessions  `json:"outside"`

	excluded int
}

// outsideSessions counts the sessions of a recorded path in no project. Path
// is empty when the sessions recorded none.
type outsideSessions struct {
	Path     string `json:"path"`
	Sessions int    `json:"sessions"`
}

// checkProjectsFlags refuses the flags --projects cannot honor.
func checkProjectsFlags(fs *flag.FlagSet) error {
	var err error
	fs.Visit(func(f *flag.Flag) {
		off := f.Value.String() == "false"
		switch {
		case f.Name == "project":
			err = errors.New("--projects does not take --project: it covers every project in the window")
		case f.Name == "draft" && !off:
			err = errors.New("--projects does not take --draft: model drafts target the global CLAUDE.md only")
		case f.Name == "dry-run" && !off:
			err = errors.New("--projects does not take --dry-run: it writes nothing and makes no model call")
		case f.Name == "all" && !off:
			err = errors.New("--projects does not take --all: run coach --project DIR --all for one project's suppressed proposals")
		}
	})
	return err
}

// projectCommandFlags are the flags the user gave that the command printed
// for one project needs to show the same numbers, quoted for the shell.
func projectCommandFlags(fs *flag.FlagSet) string {
	given := map[string]string{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = f.Value.String() })
	return commandFlags(fs.Lookup("days").Value.String(), given)
}

// weekCommandFlags is projectCommandFlags for a page read later and from
// anywhere: it always names the window's end, and files by their full path.
func weekCommandFlags(cf commonFlags, end string) (string, error) {
	given := map[string]string{"end": end}
	for name, v := range map[string]string{"config": cf.config, "root": cf.root} {
		if v == "" {
			continue
		}
		abs, err := filepath.Abs(v)
		if err != nil {
			return "", err
		}
		given[name] = abs
	}
	if cf.includeScratch {
		given["include-scratch"] = "true"
	}
	return commandFlags(strconv.Itoa(cf.days), given), nil
}

func commandFlags(days string, given map[string]string) string {
	out := " --days " + days
	for _, name := range []string{"end", "config", "root", "claude-dir"} {
		if v, ok := given[name]; ok {
			out += " --" + name + " " + coach.ShellQuote(v)
		}
	}
	for _, name := range []string{"include-scratch", "no-learn"} {
		if given[name] == "true" {
			out += " --" + name
		}
	}
	return out
}

// coachProjects is coach --projects: every project in the window, the most
// avoidable failures per session first, each with the proposal coach
// --project would rank first and the command that shows the rest. It writes
// nothing. A project whose own files cannot be read keeps its row, and the
// error comes after the output.
func coachProjects(p store.Paths, o window.Options, home, claudeDir, reportsDir, flags string, asJSON, learn bool) error {
	rep, err := coachProjectsRun(p, o, loadedOnce(p), home, claudeDir, reportsDir, learn)
	if err != nil {
		return err
	}
	if asJSON {
		err = writeJSONTo(os.Stdout, rep)
	} else {
		_, err = os.Stdout.WriteString(projectsText(rep, flags))
	}
	if err != nil {
		return err
	}
	return rep.unread()
}

// unread is an error when a project's own files could not be read.
func (r projectsReport) unread() error {
	failed := 0
	for _, row := range r.Projects {
		if row.Error != "" {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d project(s) could not be read; see their rows", failed)
	}
	return nil
}

// coachProjectsRun reads session metadata only through sel.
func coachProjectsRun(p store.Paths, o window.Options, sel selectFunc, home, claudeDir, reportsDir string, learn bool) (projectsReport, error) {
	r, err := sel(o)
	if err != nil {
		return projectsReport{}, err
	}
	// Without --end the first selection read the clock; every other window
	// ends where it did.
	o.End = r.End
	rep := projectsReport{
		Window: snapshot.Window{Start: r.Start.Format(time.RFC3339), End: r.End.Format(time.RFC3339),
			Days: o.Days, Label: r.End.Format("2006-01-02")},
		Projects: []coach.ProjectRow{}, Outside: []outsideSessions{}, excluded: r.ExcludedScratch,
	}
	var paths []string
	for _, m := range r.Kept {
		paths = append(paths, m.ProjectPath)
	}
	dirs, outside := window.Projects(paths, spellings(home), spellings(claudeDir))
	for _, dir := range dirs {
		po := o
		po.Project = dir
		pr, err := sel(po)
		if err != nil {
			return projectsReport{}, err
		}
		if len(pr.Substantive) == 0 {
			continue
		}
		fails, read := collectFailures(p, pr.Substantive)
		row := coach.ProjectRow{Project: dir, Found: dirExists(dir), Sessions: len(pr.Substantive), Failures: len(fails),
			Ranked: read >= minRankedSessions, Avoidable: avoidable(fails)}
		if read > 0 {
			row.Rate = float64(row.Avoidable) / float64(read)
			row.AvoidablePerSession = math.Round(row.Rate*100) / 100
		}
		var res coach.Result
		var earlier []projectWindow
		if row.Found {
			res, earlier, err = coachProjectRun(p, po, pr, fails, sel, claudeDir, reportsDir, learn)
		} else {
			earlier, err = earlierWindows(p, po, pr, sel)
		}
		var own projectError
		if errors.As(err, &own) {
			row.Error = own.Error()
		} else if err != nil {
			return projectsReport{}, err
		}
		row.Trend = projectTrend(append([]projectWindow{{pr, fails, read}}, earlier...), o.Days)
		for i, q := range res.Proposals {
			if q.Status != coach.StatusNew && q.Status != coach.StatusReapplySuggested {
				continue
			}
			if row.Top == nil {
				row.Top = &res.Proposals[i]
			}
			row.Proposals++
		}
		rep.Projects = append(rep.Projects, row)
	}
	slices.SortFunc(rep.Projects, worstFirst)
	count := map[string]int{}
	for _, s := range r.Substantive {
		count[filepath.Clean(s.Meta.ProjectPath)]++
	}
	for _, path := range outside {
		n := count[path]
		if n == 0 {
			continue
		}
		if path == "." {
			path = ""
		}
		rep.Outside = append(rep.Outside, outsideSessions{Path: path, Sessions: n})
	}
	return rep, nil
}

// worstFirst orders projects by avoidable failures per session, then sessions,
// then path. Those with too few sessions to rank come last.
func worstFirst(a, b coach.ProjectRow) int {
	if a.Ranked != b.Ranked {
		if a.Ranked {
			return -1
		}
		return 1
	}
	return cmp.Or(cmp.Compare(b.Rate, a.Rate), cmp.Compare(b.Sessions, a.Sessions), cmp.Compare(a.Project, b.Project))
}

func avoidable(fails []failures.Failure) int {
	n := 0
	for _, f := range fails {
		if f.SelfInflicted {
			n++
		}
	}
	return n
}

// projectTrend compares a project's windows, given the newest first.
func projectTrend(windows []projectWindow, days int) coach.Trend {
	var out []coach.TrendWindow
	for _, w := range slices.Backward(windows) {
		out = append(out, coach.TrendWindow{Start: w.Start.Format(time.RFC3339), End: w.End.Format(time.RFC3339),
			Sessions: len(w.Substantive), SessionsRead: w.read, Avoidable: avoidable(w.fails)})
	}
	return coach.NewTrend(out, minRankedSessions, days)
}

// loadedOnce selects windows from metadata read once, at the first call.
func loadedOnce(p store.Paths) selectFunc {
	load := sync.OnceValues(func() (window.Loaded, error) { return window.Load(p) })
	return func(o window.Options) (window.Result, error) {
		l, err := load()
		if err != nil {
			return window.Result{}, err
		}
		return l.Select(o), nil
	}
}

// spellings is dir made absolute, and with its symlinks resolved when that
// differs: a session records its directory in either form.
func spellings(dir string) []string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return []string{dir}
	}
	out := []string{abs}
	if real, err := filepath.EvalSymlinks(abs); err == nil && real != abs {
		out = append(out, real)
	}
	return out
}

// projectsText is the ranked list as the command prints it.
func projectsText(rep projectsReport, flags string) string {
	if len(rep.Projects) == 0 && len(rep.Outside) == 0 {
		return fmt.Sprintf("no substantive sessions between %s and %s (%d excluded as scratch or eval)\n",
			rep.Window.Start[:len("2006-01-02")], rep.Window.Label, rep.excluded)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "coach  %s .. %s  (%dd)  %d project(s), most avoidable failures per session first\n",
		rep.Window.Start[:len("2006-01-02")], rep.Window.Label, rep.Window.Days, len(rep.Projects))
	unranked := false
	for i, r := range rep.Projects {
		if !r.Ranked && !unranked {
			unranked = true
			fmt.Fprintf(&b, "\ntoo few sessions read to rank (fewer than %d):\n", minRankedSessions)
		}
		fmt.Fprintf(&b, "\n%d. %s  %d session(s), %d failed call(s), %d avoidable, %d to propose; %s\n",
			i+1, coach.Printable(r.Project), r.Sessions, r.Failures, r.Avoidable, r.Proposals, r.RateText())
		switch {
		case !r.Found:
			b.WriteString("   directory not found, nothing proposed\n")
			continue
		case r.Error != "":
			fmt.Fprintf(&b, "   error: %s\n", coach.Printable(r.Error))
		case r.Top == nil:
			b.WriteString("   nothing new to propose\n")
		default:
			fmt.Fprintf(&b, "   %s %s (%s)\n", r.Top.Rule, coach.Printable(r.Top.Title), r.Top.StatusText())
			for _, c := range r.Top.Next {
				fmt.Fprintf(&b, "   %s\n", c)
			}
		}
		fmt.Fprintf(&b, "   weekly-insights coach --project %s%s\n", coach.ShellQuote(r.Project), flags)
	}
	if len(rep.Outside) > 0 {
		n, dirs := rep.outsideText()
		fmt.Fprintf(&b, "\n%d session(s) in no project: %s\n", n, coach.Printable(dirs))
	}
	if len(rep.Projects) > 0 {
		b.WriteString("\nnothing was written: a project's command above saves its proposals for coach apply\n")
	}
	return b.String()
}

// outsideText is how many sessions are in no project, and where they were.
func (r projectsReport) outsideText() (int, string) {
	n := 0
	var dirs []string
	for _, s := range r.Outside {
		n += s.Sessions
		name := "(no directory recorded)"
		if s.Path != "" {
			name = s.Path
		}
		dirs = append(dirs, fmt.Sprintf("%s (%d)", name, s.Sessions))
	}
	return n, strings.Join(dirs, ", ")
}
