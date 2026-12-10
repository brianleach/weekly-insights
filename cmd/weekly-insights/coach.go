package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/safeio"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// cmdCoach prints ranked proposals for the global CLAUDE.md and allow list,
// and writes them to the reports directory. It only reads the Claude config
// directory.
func cmdCoach(args []string) error {
	if len(args) > 0 && (args[0] == "apply" || args[0] == "revert") {
		return cmdCoachApply(os.Stdout, args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "check" {
		return cmdCoachCheck(os.Stdout, args[1:])
	}
	if len(args) > 0 && args[0] == "history" {
		return cmdCoachHistory(os.Stdout, args[1:])
	}
	fs := flag.NewFlagSet("coach", flag.ExitOnError)
	var cf commonFlags
	cf.bind(fs)
	asJSON := fs.Bool("json", false, "print the proposals as JSON")
	claudeDir := fs.String("claude-dir", "", "Claude config directory to read CLAUDE.md and settings.json from (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	all := fs.Bool("all", false, "list the suppressed proposals with their reasons")
	noLearn := fs.Bool("no-learn", false, "rank without the history of applied fixes, as before learning")
	if err := fs.Parse(args); err != nil {
		return err
	}
	p, o, err := cf.resolve()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	r, err := window.Select(p, o)
	if err != nil {
		return err
	}
	fails := failures.Collect(p, r.Substantive)
	res, err := coachRun(p, o, r, fails, nil, resolveClaudeDir(*claudeDir, home), filepath.Join(home, "claude-weekly-insights"), !*noLearn)
	if err != nil {
		return err
	}
	path, err := writeProposals(filepath.Join(home, "claude-weekly-insights"), o.Days, r.End.Format("2006-01-02"), res)
	if err != nil {
		return err
	}
	if *asJSON {
		err = writeJSONTo(os.Stdout, res)
	} else {
		fmt.Print(coach.TextAll(res, fmt.Sprintf("coach  %s .. %s  (%dd)",
			r.Start.Format("2006-01-02"), r.End.Format("2006-01-02"), o.Days), *all))
	}
	fmt.Fprintf(os.Stderr, "proposals saved: %s\n", path)
	return err
}

// cmdCoachApply is `coach apply <id>...` and `coach revert <id>`. Both are
// dry runs unless --write is given.
func cmdCoachApply(w io.Writer, verb string, args []string) error {
	fs := flag.NewFlagSet("coach "+verb, flag.ContinueOnError)
	write := fs.Bool("write", false, "apply the change; without it nothing is written")
	claudeDir := fs.String("claude-dir", "", "Claude config directory holding CLAUDE.md and settings.json (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	proposals := fs.String("proposals", "", "proposals file (default the newest under ~/claude-weekly-insights/coach)")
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
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	opt := coach.Options{
		ClaudeDir:  resolveClaudeDir(*claudeDir, home),
		ReportsDir: filepath.Join(home, "claude-weekly-insights"),
		Write:      *write,
	}
	var out []coach.Outcome
	if verb == "revert" {
		if len(ids) != 1 {
			return errors.New("usage: weekly-insights coach revert <id> [--write]")
		}
		var o coach.Outcome
		o, err = coach.Revert(ids[0], opt)
		if err == nil {
			out = append(out, o)
		}
	} else {
		if len(ids) == 0 {
			return errors.New("usage: weekly-insights coach apply <id>... [--proposals FILE] [--claude-dir DIR] [--write]")
		}
		res, path, err := coach.LoadProposals(opt.ReportsDir, *proposals)
		if err != nil {
			return err
		}
		// Suppression filters the list; it never blocks an explicit choice.
		pool := append(append([]coach.Proposal{}, res.Proposals...), res.Suppressed...)
		ps, err := coach.Select(pool, ids)
		if err != nil {
			return err
		}
		opt.Label, opt.Days = coach.LabelOf(path), coach.DaysOf(path)
		out, err = coach.Apply(ps, opt)
		printOutcomes(w, out, *write, err)
		return err
	}
	printOutcomes(w, out, *write, err)
	return err
}

func printOutcomes(w io.Writer, out []coach.Outcome, write bool, err error) {
	for _, o := range out {
		fmt.Fprintf(w, "%s  %s\n", o.ID, o.Path)
		if o.Note != "" {
			fmt.Fprintf(w, "no change: %s\n", o.Note)
			continue
		}
		fmt.Fprint(w, o.Diff)
		if o.Backup != "" {
			fmt.Fprintf(w, "backup: %s\n", o.Backup)
		}
		if write {
			fmt.Fprintf(w, "written, sha256 %s\n", o.SHA256)
		}
	}
	if !write && err == nil {
		fmt.Fprintln(w, "dry run: nothing was written; add --write to apply")
	}
}

// resolveClaudeDir is the flag, else CLAUDE_CONFIG_DIR, else ~/.claude.
func resolveClaudeDir(flagValue, home string) string {
	if flagValue != "" {
		return flagValue
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(home, ".claude")
}

// coachRun gathers the rule inputs. cur is the window's snapshot when the
// caller already has it; otherwise the saved one is used, or one is built in
// memory and not saved. With learn, the history of applied fixes under
// reportsDir ranks the proposals.
func coachRun(p store.Paths, o window.Options, r window.Result, fails []failures.Failure,
	cur *snapshot.Snapshot, claudeDir, reportsDir string, learn bool) (coach.Result, error) {
	snaps, err := snapshot.List(p)
	if err != nil {
		return coach.Result{}, err
	}
	label := r.End.Format("2006-01-02")
	if cur == nil {
		for i := range snaps {
			if snaps[i].Window.Label == label && snaps[i].Window.Days == o.Days {
				cur = &snaps[i]
			}
		}
	}
	if cur == nil {
		s := snapshot.Build(r, o.Days, nil)
		s.Failures = failures.SnapshotSummary(failures.Summarize(fails, len(r.Substantive)))
		cur = &s
	}
	files, notes, err := readClaudeFiles(claudeDir)
	if err != nil {
		return coach.Result{}, err
	}
	in := coach.Input{Current: *cur, Previous: snaps, Failures: fails, ClaudeMD: files.ClaudeMD, Allow: files.Allow}
	if in.Verdicts, err = coach.LatestVerdicts(reportsDir); err != nil {
		return coach.Result{}, err
	}
	if learn {
		h, err := loadHistory(reportsDir)
		if err != nil {
			return coach.Result{}, err
		}
		in.History = &h
	}
	res := coach.Propose(in)
	res.Notes = append(res.Notes, notes...)
	return res, nil
}

// readClaudeFiles reads CLAUDE.md and the settings allow list. A missing
// file is empty; settings.json that is not JSON reads as an empty allow list
// with a note.
func readClaudeFiles(claudeDir string) (coach.Files, []string, error) {
	var f coach.Files
	md, err := os.ReadFile(filepath.Join(claudeDir, "CLAUDE.md"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return f, nil, err
	}
	f.ClaudeMD = string(md)
	b, err := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return f, nil, err
	}
	var notes []string
	if len(b) > 0 {
		var settings struct {
			Permissions struct {
				Allow []string `json:"allow"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal(b, &settings); err != nil {
			notes = append(notes, "settings.json is not valid JSON, so the allow list was read as empty: "+err.Error())
		}
		f.Allow = settings.Permissions.Allow
	}
	return f, notes, nil
}

// writeProposals writes <dir>/coach/proposals-<days>d-<end>.json owner-only.
func writeProposals(dir string, days int, end string, res coach.Result) (string, error) {
	out := filepath.Join(dir, "coach")
	if err := os.MkdirAll(out, 0o700); err != nil {
		return "", fmt.Errorf("creating %s: %w", out, err)
	}
	j, err := marshalIndent(res)
	if err != nil {
		return "", err
	}
	path := filepath.Join(out, fmt.Sprintf("proposals-%dd-%s.json", days, end))
	return path, safeio.WriteFile(path, append(j, '\n'), 0o600)
}
