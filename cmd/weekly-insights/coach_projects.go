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
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// minRankedSessions is how many substantive sessions a project needs before
// its failure rate is ranked: one bad session is not a pattern.
const minRankedSessions = 3

// projectsReport is what coach --projects prints with --json.
type projectsReport struct {
	Window   snapshot.Window   `json:"window"`
	Projects []projectRow      `json:"projects"`
	Outside  []outsideSessions `json:"outside"`

	excluded int
}

// projectRow is one project's window. Error replaces the proposals when one
// of the project's own files cannot be read.
type projectRow struct {
	Project   string `json:"project"`
	Ranked    bool   `json:"ranked"`
	Sessions  int    `json:"sessions"`
	Failures  int    `json:"failures"`
	Avoidable int    `json:"avoidable"`
	// AvoidablePerSession is rounded for reading; ranking uses the counts.
	AvoidablePerSession float64 `json:"avoidable_per_session"`
	// Proposals counts those worth applying: new or reapply_suggested. Top is
	// the first of them.
	Proposals int             `json:"proposals"`
	Top       *coach.Proposal `json:"top"`
	Error     string          `json:"error,omitempty"`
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
	out := " --days " + fs.Lookup("days").Value.String()
	for _, name := range []string{"end", "config", "root", "claude-dir"} {
		if v, ok := given[name]; ok {
			out += " --" + name + " " + shellQuote(v)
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
	loaded, err := window.Load(p)
	if err != nil {
		return err
	}
	sel := func(o window.Options) (window.Result, error) { return loaded.Select(o), nil }
	rep, err := coachProjectsRun(p, o, sel, home, claudeDir, reportsDir, learn)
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
	failed := 0
	for _, row := range rep.Projects {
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
		Projects: []projectRow{}, Outside: []outsideSessions{}, excluded: r.ExcludedScratch,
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
		fails := failures.Collect(p, pr.Substantive)
		row := projectRow{Project: dir, Sessions: len(pr.Substantive), Failures: len(fails),
			Ranked: len(pr.Substantive) >= minRankedSessions}
		for _, f := range fails {
			if f.SelfInflicted {
				row.Avoidable++
			}
		}
		row.AvoidablePerSession = math.Round(row.rate()*100) / 100
		res, err := coachProjectRun(p, po, pr, fails, sel, claudeDir, reportsDir, learn)
		var own projectError
		if errors.As(err, &own) {
			row.Error = own.Error()
		} else if err != nil {
			return projectsReport{}, err
		}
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
	slices.SortFunc(rep.Projects, func(a, b projectRow) int {
		if a.Ranked != b.Ranked {
			if a.Ranked {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.rate(), a.rate()), cmp.Compare(b.Sessions, a.Sessions), cmp.Compare(a.Project, b.Project))
	})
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

func (r projectRow) rate() float64 { return float64(r.Avoidable) / float64(r.Sessions) }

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
			fmt.Fprintf(&b, "\ntoo few sessions to rank (fewer than %d):\n", minRankedSessions)
		}
		fmt.Fprintf(&b, "\n%d. %s  %d session(s), %d failed call(s), %d avoidable (%.2f per session), %d to propose\n",
			i+1, printable(r.Project), r.Sessions, r.Failures, r.Avoidable, r.AvoidablePerSession, r.Proposals)
		switch {
		case r.Error != "":
			fmt.Fprintf(&b, "   error: %s\n", printable(r.Error))
		case r.Top == nil:
			b.WriteString("   nothing new to propose\n")
		default:
			fmt.Fprintf(&b, "   %s %s (%s)\n", r.Top.Rule, printable(r.Top.Title), r.Top.Status)
		}
		fmt.Fprintf(&b, "   weekly-insights coach --project %s%s\n", shellQuote(r.Project), flags)
	}
	if len(rep.Outside) > 0 {
		n := 0
		var dirs []string
		for _, s := range rep.Outside {
			n += s.Sessions
			name := "(no directory recorded)"
			if s.Path != "" {
				name = printable(s.Path)
			}
			dirs = append(dirs, fmt.Sprintf("%s (%d)", name, s.Sessions))
		}
		fmt.Fprintf(&b, "\n%d session(s) in no project: %s\n", n, strings.Join(dirs, ", "))
	}
	if len(rep.Projects) > 0 {
		b.WriteString("\nnothing was written: a project's command above saves its proposals for coach apply\n")
	}
	return b.String()
}

// printable is s with every byte of an unprintable or invalid character as a
// \ooo escape. Paths come from transcripts, and a raw control character
// could rewrite the terminal.
func printable(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if unicode.IsPrint(r) && (r != utf8.RuneError || n > 1) {
			b.WriteString(s[i : i+n])
		} else {
			for _, c := range []byte(s[i : i+n]) {
				fmt.Fprintf(&b, `\%03o`, c)
			}
		}
		i += n
	}
	return b.String()
}

// shellQuote quotes s as one shell word. A value printable would change is
// written in the $'...' form, which bash, zsh and ksh read back exactly.
// Its quotes are octal escapes too: a shell without that form then reads a
// wrong path, but still one word, and runs nothing from it.
func shellQuote(s string) string {
	if printable(s) == s {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return "$'" + printable(strings.NewReplacer(`\`, `\\`, "'", `\047`).Replace(s)) + "'"
}
