package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/brianleach/weekly-insights/internal/auth"
	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/prompt"
	"github.com/brianleach/weekly-insights/internal/runner"
	"github.com/brianleach/weekly-insights/internal/safeio"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// cmdCoach prints ranked proposals for the global CLAUDE.md and allow list,
// and writes them to the reports directory; with --projects it prints every
// project in the window instead and writes nothing. It only reads the Claude
// config directory.
func cmdCoach(args []string) error {
	if len(args) > 0 && (args[0] == "apply" || args[0] == "revert") {
		return cmdCoachApply(os.Stdout, args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "reword" {
		return cmdCoachReword(os.Stdout, os.Stdin, args[1:])
	}
	if len(args) > 0 && args[0] == "accept" {
		return cmdCoachAccept(os.Stdout, args[1:])
	}
	if len(args) > 0 && args[0] == "track" {
		return cmdCoachTrack(os.Stdout, args[1:])
	}
	if len(args) > 0 && args[0] == "untrack" {
		return cmdCoachUntrack(os.Stdout, args[1:])
	}
	if len(args) > 0 && args[0] == "check" {
		return cmdCoachCheck(os.Stdout, args[1:])
	}
	if len(args) > 0 && args[0] == "history" {
		return cmdCoachHistory(os.Stdout, args[1:])
	}
	if len(args) > 0 && args[0] == "show" {
		return cmdCoachShow(os.Stdout, args[1:])
	}
	fs := flag.NewFlagSet("coach", flag.ExitOnError)
	var cf commonFlags
	cf.bind(fs)
	asJSON := fs.Bool("json", false, "print the proposals as JSON")
	claudeDir := fs.String("claude-dir", "", "Claude config directory to read CLAUDE.md and settings.json from (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	all := fs.Bool("all", false, "list the suppressed proposals with their reasons")
	noLearn := fs.Bool("no-learn", false, "rank without the history of applied fixes, as before learning")
	draft := fs.Bool("draft", false, "ask your own claude -p to draft CLAUDE.md fixes for friction no rule covers (sends the uncovered counts; see README)")
	dryRun := fs.Bool("dry-run", false, "with --draft: print the gaps and the exact input; make no model call and save nothing")
	claudeBin := fs.String("claude", "claude", "path to the Claude Code binary, for --draft")
	draftTimeout := fs.Duration("draft-timeout", coach.DefaultDraftTimeout, "limit for the --draft model call")
	projectFlag := fs.String("project", "", "propose fixes for DIR/CLAUDE.md from the sessions under DIR only (read only; allow rules and drafts stay global)")
	projects := fs.Bool("projects", false, "rank every project in the window by avoidable failures, each with its top fix (writes nothing)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *projects {
		if err := checkProjectsFlags(fs); err != nil {
			return err
		}
	}
	if err := checkProjectFlag(fs); err != nil {
		return err
	}
	if *projectFlag != "" && *draft {
		return errors.New("--draft does not take --project: model drafts target the global CLAUDE.md only")
	}
	if *dryRun && !*draft {
		return errors.New("--dry-run needs --draft")
	}
	var d *coachDraft
	if *draft {
		d = &coachDraft{ClaudeBin: *claudeBin, Timeout: *draftTimeout, DryRun: *dryRun, Out: os.Stdout}
	}
	p, o, err := cf.resolve()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if *projects {
		return coachProjects(p, o, home, resolveClaudeDir(*claudeDir, home),
			filepath.Join(home, "claude-weekly-insights"), projectCommandFlags(fs), *asJSON, !*noLearn)
	}
	if *projectFlag != "" {
		return coachProject(p, o, *projectFlag, resolveClaudeDir(*claudeDir, home),
			filepath.Join(home, "claude-weekly-insights"), *asJSON, *all, !*noLearn)
	}
	r, err := window.Select(p, o)
	if err != nil {
		return err
	}
	fails := failures.Collect(p, r.Substantive)
	res, err := coachRun(p, o, r, fails, nil, resolveClaudeDir(*claudeDir, home), filepath.Join(home, "claude-weekly-insights"), !*noLearn, d)
	if err != nil || (d != nil && d.DryRun) {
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
	proposals := fs.String("proposals", "", "proposals file (default the newest under ~/claude-weekly-insights/coach, or under coach/projects/<key> with --project)")
	projectFlag := fs.String("project", "", "apply or revert a fix for DIR/CLAUDE.md, from coach --project DIR (writes only DIR/CLAUDE.md and the reports directory)")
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
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	opt := coach.Options{
		ClaudeDir:  resolveClaudeDir(*claudeDir, home),
		ReportsDir: filepath.Join(home, "claude-weekly-insights"),
		Write:      *write,
	}
	if *projectFlag != "" {
		if opt.Project, err = projectDir(*projectFlag, opt.ClaudeDir); err != nil {
			return err
		}
	}
	var out []coach.Outcome
	if verb == "revert" {
		if len(ids) != 1 {
			return errors.New("usage: weekly-insights coach revert <id> [--project DIR] [--write]")
		}
		var o coach.Outcome
		o, err = coach.Revert(ids[0], opt)
		if err == nil {
			out = append(out, o)
		}
	} else {
		if len(ids) == 0 {
			return errors.New("usage: weekly-insights coach apply <id>... [--project DIR] [--proposals FILE] [--claude-dir DIR] [--write]")
		}
		var res coach.Result
		var path string
		if opt.Project != "" {
			res, path, err = coach.LoadProjectProposals(opt.ReportsDir, opt.Project, *proposals)
		} else {
			res, path, err = coach.LoadProposals(opt.ReportsDir, *proposals)
		}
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
		if o.BlockOnly {
			fmt.Fprintln(w, "takes out this fix only; the rest of the file stays")
		}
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

// coachDraft is how coach --draft runs. Summary is set by coachRun for the
// week bundle's step line.
type coachDraft struct {
	ClaudeBin string
	Timeout   time.Duration
	// DryRun prints the gaps and the exact input to Out and calls nothing.
	DryRun  bool
	Out     io.Writer
	Summary string
}

// coachRun gathers the rule inputs. cur is the window's snapshot when the
// caller already has it; otherwise the saved one is used, or one is built in
// memory and not saved. With learn, the history of applied fixes under
// reportsDir ranks the proposals.
func coachRun(p store.Paths, o window.Options, r window.Result, fails []failures.Failure,
	cur *snapshot.Snapshot, claudeDir, reportsDir string, learn bool, d *coachDraft) (coach.Result, error) {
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
	recs, err := coach.Records(reportsDir)
	if err != nil {
		if learn {
			return coach.Result{}, err
		}
		notes = append(notes, fmt.Sprintf("a reworded fix may be proposed again, as the applied fixes could not be read: %v", err))
	}
	in := coach.Input{Current: *cur, Previous: snaps, Failures: fails, ClaudeMD: files.ClaudeMD, Allow: files.Allow,
		FrictionSessions: snapshot.FrictionSessions(r.Substantive), InPlace: coach.InPlace(recs, files)}
	if in.Verdicts, err = coach.LatestVerdicts(reportsDir); err != nil {
		return coach.Result{}, err
	}
	coach.DropReplacedWords(in.Verdicts, recs)
	if learn {
		h, err := loadHistory(reportsDir)
		if err != nil {
			return coach.Result{}, err
		}
		in.History = &h
	}
	res := coach.Propose(in)
	if d != nil {
		var dnotes []string
		if res, dnotes, err = draftRun(in, res, fails, o.Days, label, reportsDir, d); err != nil {
			return res, err
		}
		res.Notes = append(res.Notes, dnotes...)
	}
	res.Notes = append(res.Notes, notes...)
	return res, nil
}

// draftRun finds the gaps the rules left and, unless it is a dry run, asks
// the model for fixes and ranks them with the rules' proposals. A failed
// call is a note: the rule proposals stand.
func draftRun(in coach.Input, res coach.Result, fails []failures.Failure, days int, label, reportsDir string,
	d *coachDraft) (coach.Result, []string, error) {
	gaps, notes := coach.Gaps(in.Current, fails, res)
	recs, err := coach.Records(reportsDir)
	if err != nil {
		return res, nil, err
	}
	fillChanges(reportsDir, recs)
	h := in.History
	if h == nil {
		built, err := loadHistory(reportsDir)
		if err != nil {
			return res, nil, err
		}
		h = &built
	}
	if line, ok := coach.DraftsNotStuck(*h); ok {
		if d.Out != nil {
			fmt.Fprintln(d.Out, line)
		} else {
			notes = append(notes, line)
		}
	}
	gaps, held := coach.WithDraftHistory(gaps, recs, *h)
	notes = append(notes, held...)
	if d.DryRun {
		input, kept, dropped := coach.DraftInput(gaps)
		for _, g := range kept {
			fmt.Fprintf(d.Out, "gap %s  %d events, %d sessions of %d\n", g.Key, g.Count, g.Sessions, g.Population)
		}
		for _, n := range append(notes, dropped...) {
			fmt.Fprintf(d.Out, "note: %s\n", n)
		}
		fmt.Fprintf(d.Out, "--- stdin (%d bytes) ---\n%s--- end stdin ---\n", len(input), input)
		fmt.Fprintf(d.Out, "%d gap(s) would be sent; prompt is %d chars; nothing was sent\n", len(kept), len(prompt.CoachDraft()))
		return res, nil, nil
	}
	if len(gaps) == 0 {
		d.Summary = "no gaps: nothing over a gap threshold lacks a rule proposal"
		if len(notes) > 0 {
			d.Summary = notes[0]
		}
		return res, notes, nil
	}
	dir := filepath.Join(reportsDir, "coach")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return res, nil, fmt.Errorf("creating %s: %w", dir, err)
	}
	token, _ := auth.Resolve()
	ps, more, err := coach.Draft(context.Background(), gaps, coach.DraftOptions{
		ClaudeBin: d.ClaudeBin, Token: token, Timeout: d.Timeout, Stderr: os.Stderr,
		ReplyPath: filepath.Join(dir, fmt.Sprintf("drafts-%dd-%s.txt", days, label)),
	})
	notes = append(notes, more...)
	if err != nil {
		if errors.Is(err, runner.ErrNotLoggedIn) {
			err = fmt.Errorf("%w: run `claude` once to log in, or store a token with `weekly-insights auth`", err)
		}
		notes = append(notes, "draft failed, rule proposals only: "+err.Error())
		d.Summary = fmt.Sprintf("%d gap(s), draft failed: %v", len(gaps), err)
		return res, notes, nil
	}
	in.Drafted = ps
	res = coach.Propose(in)
	d.Summary = fmt.Sprintf("%d gap(s), %d draft(s) kept", len(gaps), len(ps))
	return res, notes, nil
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

// checkProjectFlag refuses a --project given with an empty value, such as an
// unset shell variable, which would otherwise run the global command.
func checkProjectFlag(fs *flag.FlagSet) error {
	var err error
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "project" && f.Value.String() == "" {
			err = errors.New("--project needs a directory")
		}
	})
	return err
}

// projectDir makes --project DIR absolute and cleaned, and refuses the
// filesystem root and the Claude config directory, whose CLAUDE.md is the
// global one.
func projectDir(flagValue, claudeDir string) (string, error) {
	dir, err := filepath.Abs(flagValue)
	if err != nil {
		return "", err
	}
	dir = filepath.Clean(dir)
	if filepath.Dir(dir) == dir {
		return "", fmt.Errorf("--project %s is the filesystem root", dir)
	}
	if cd, err := filepath.Abs(claudeDir); err == nil && filepath.Clean(cd) == dir {
		return "", fmt.Errorf("--project %s is the Claude config directory: its CLAUDE.md is the global one", dir)
	}
	return dir, nil
}

// coachProject is coach --project: proposals for one project's CLAUDE.md
// from that project's sessions only, over windows built in memory, saved
// under coach/projects/<key>/. It reads DIR/CLAUDE.md and writes nothing to
// DIR or to the snapshot directory.
func coachProject(p store.Paths, o window.Options, flagValue, claudeDir, reportsDir string, asJSON, all, learn bool) error {
	dir, err := projectDir(flagValue, claudeDir)
	if err != nil {
		return err
	}
	o.Project = dir
	r, err := window.Select(p, o)
	if err != nil {
		return err
	}
	sel := func(o window.Options) (window.Result, error) { return window.Select(p, o) }
	res, _, err := coachProjectRun(p, o, r, failures.Collect(p, r.Substantive), sel, claudeDir, reportsDir, learn)
	if err != nil {
		return err
	}
	path, err := writeProjectProposals(reportsDir, dir, o.Days, r.End.Format("2006-01-02"), res)
	if err != nil {
		return err
	}
	if asJSON {
		err = writeJSONTo(os.Stdout, res)
	} else {
		fmt.Print(coach.TextAll(res, fmt.Sprintf("coach  %s .. %s  (%dd)  project %s  %d sessions in project, %d in other projects",
			r.Start.Format("2006-01-02"), r.End.Format("2006-01-02"), o.Days, dir, len(r.Kept), r.OtherProject), all))
	}
	fmt.Fprintf(os.Stderr, "proposals saved: %s\n", path)
	return err
}

// selectFunc selects one window's sessions.
type selectFunc func(window.Options) (window.Result, error)

// projectError is a failure to read one project's own files, which says
// nothing about any other project.
type projectError struct{ error }

func (e projectError) Unwrap() error { return e.error }

// projectWindow is one window of a project's sessions, their failed calls and
// how many of the sessions had a transcript to read them from.
type projectWindow struct {
	window.Result
	fails []failures.Failure
	read  int
}

// collectFailures is replaced in tests that count the transcripts read.
var collectFailures = failures.CollectCounted

// earlierWindows are the RisingWindows windows before r, the newest first.
func earlierWindows(p store.Paths, o window.Options, r window.Result, sel selectFunc) ([]projectWindow, error) {
	var out []projectWindow
	for i := 0; i < coach.RisingWindows; i++ {
		o.End = r.Start.Add(-time.Second)
		var err error
		if r, err = sel(o); err != nil {
			return nil, err
		}
		fails, read := collectFailures(p, r.Substantive)
		out = append(out, projectWindow{r, fails, read})
	}
	return out, nil
}

// coachProjectRun builds the project's window and the RisingWindows windows
// before it in memory, each from the project's sessions only, and proposes.
// r and fails are the window's sessions and failures; sel selects the windows
// before it, which it returns as well, also with a projectError.
// With learn, the history of the project's own fixes ranks the proposals. The
// latest verdicts apply either way, the project's own over the global ones,
// and no project ID matches a global one.
func coachProjectRun(p store.Paths, o window.Options, r window.Result, fails []failures.Failure,
	sel selectFunc, claudeDir, reportsDir string, learn bool) (coach.Result, []projectWindow, error) {
	if len(r.Substantive) == 0 {
		return coach.Result{Proposals: []coach.Proposal{}, Project: o.Project,
			Notes: []string{fmt.Sprintf("no substantive sessions under %s in this window", o.Project)}}, nil, nil
	}
	cur := projectSnapshot(p, o.Days, r, fails)
	earlier, err := earlierWindows(p, o, r, sel)
	if err != nil {
		return coach.Result{}, nil, err
	}
	var prev []snapshot.Snapshot
	for _, w := range earlier {
		prev = append(prev, projectSnapshot(p, o.Days, w.Result, w.fails))
	}
	files, notes, err := readClaudeFiles(claudeDir)
	if err != nil {
		return coach.Result{}, nil, err
	}
	md, err := os.ReadFile(filepath.Join(o.Project, "CLAUDE.md"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return coach.Result{}, earlier, projectError{err}
	}
	global, err := coach.Records(reportsDir)
	if err != nil {
		return coach.Result{}, nil, err
	}
	in := coach.Input{Current: cur, Previous: prev, Failures: fails, ClaudeMD: string(md) + "\n" + files.ClaudeMD,
		Project: o.Project, FrictionSessions: snapshot.FrictionSessions(r.Substantive),
		InPlace: coach.InPlace(global, files)}
	if in.Verdicts, err = coach.LatestVerdicts(reportsDir); err != nil {
		return coach.Result{}, nil, err
	}
	coach.DropReplacedWords(in.Verdicts, global)
	own, err := coach.LatestProjectVerdicts(reportsDir, o.Project)
	if err != nil {
		return coach.Result{}, earlier, projectError{err}
	}
	recs, err := coach.ProjectRecords(reportsDir, o.Project)
	if err != nil {
		return coach.Result{}, nil, err
	}
	maps.Copy(in.InPlace, coach.InPlace(recs, coach.Files{ClaudeMD: string(md)}))
	// A verdict from before a revert, a rewording or a later apply says nothing about the
	// fix as it stands now.
	for _, rec := range coach.Active(recs) {
		if v, ok := own[rec.ID]; ok && !v.CheckedAt.Before(rec.Since()) {
			in.Verdicts[rec.ID] = v
		}
	}
	if learn {
		h, err := loadProjectHistory(reportsDir, o.Project)
		if err != nil {
			// The shared records were read above, so this is the project's own.
			return coach.Result{}, earlier, projectError{err}
		}
		in.History = &h
	}
	res := coach.Propose(in)
	res.Notes = append(res.Notes, notes...)
	return res, earlier, nil
}

// projectSnapshot is a window's snapshot built in memory, as coachRun builds
// one when none is saved.
func projectSnapshot(p store.Paths, days int, r window.Result, fails []failures.Failure) snapshot.Snapshot {
	s := snapshot.Build(r, days, nil)
	s.Failures = failures.SnapshotSummary(failures.Summarize(fails, len(r.Substantive)))
	return s
}

// writeProjectProposals writes
// <dir>/coach/projects/<key>/proposals-<days>d-<end>.json owner-only, where
// the global newest-proposals glob never looks.
func writeProjectProposals(dir, project string, days int, end string, res coach.Result) (string, error) {
	out := filepath.Join(dir, "coach", "projects", coach.ProjectKey(project))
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
