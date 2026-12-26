package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/extract"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// cmdCoachCheck is `coach check`: every applied fix not reverted, judged
// against the snapshots saved after it. It reads the Claude config directory
// and appends the verdicts to coach/checks.jsonl. With --project it judges
// that project's fixes against the project's own windows instead.
func cmdCoachCheck(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach check", flag.ContinueOnError)
	var cf commonFlags
	fs.StringVar(&cf.config, "config", "", "path to a JSON config file")
	fs.StringVar(&cf.root, "root", "", "override the usage-data directory (for testing)")
	asJSON := fs.Bool("json", false, "print the verdicts as JSON")
	claudeDir := fs.String("claude-dir", "", "Claude config directory to read CLAUDE.md and settings.json from (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	projectFlag := fs.String("project", "", "judge the fixes applied to DIR/CLAUDE.md against windows of DIR's sessions only (reads only the recorded target file)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := checkProjectFlag(fs); err != nil {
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
	reports := filepath.Join(home, "claude-weekly-insights")
	cd, now := resolveClaudeDir(*claudeDir, home), time.Now().UTC()
	var project string
	var vs []coach.Verdict
	if *projectFlag != "" {
		if project, err = projectDir(*projectFlag, cd); err != nil {
			return err
		}
		vs, err = runCoachCheckProject(p, o.Config, loadedOnce(p), reports, project, now)
	} else {
		vs, err = runCoachCheck(p, o.Config, reports, cd, now)
	}
	if err != nil {
		return err
	}
	own, err := runOwnCheck(p, o.Config, reports, cd, project, now)
	if err != nil {
		return err
	}
	if *asJSON {
		b, err := marshalIndent(append(vs, own...))
		if err != nil {
			return err
		}
		_, err = w.Write(append(b, '\n'))
		return err
	}
	text := coach.CheckText(vs)
	if project != "" {
		text = "project " + coach.Printable(project) + "\n" + text
		if len(vs) == 0 {
			text = "no applied fixes for project " + coach.Printable(project) + "\n"
		}
	}
	_, err = io.WriteString(w, text+afterCommands(fs, project, vs)+coach.OwnChecksText(own)+ownCommands(fs, p, o.Config, project, own, now))
	return err
}

// afterCommands is a line for every fix that regressed, with the command that
// shows what still happened, and for every one edited by hand, with the command
// that accepts the edit, over the same files as this check.
func afterCommands(fs *flag.FlagSet, project string, vs []coach.Verdict) string {
	flags := ""
	if project != "" {
		flags = " --project " + coach.ShellQuote(project)
	}
	accept := flags
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "claude-dir" {
			accept += " --claude-dir " + coach.ShellQuote(f.Value.String())
		}
		if f.Name == "config" || f.Name == "root" || f.Name == "claude-dir" {
			flags += " --" + f.Name + " " + coach.ShellQuote(f.Value.String())
		}
	})
	out := ""
	for _, v := range vs {
		if v.Outcome == coach.OutcomeRegressed {
			out += "regressed, see what still happened: weekly-insights coach show --after " + coach.ShellQuote(v.ID) + flags + "\n"
		}
		if v.Outcome == coach.OutcomeEdited {
			out += "edited by hand, not judged until you accept it: weekly-insights coach accept " + coach.ShellQuote(v.ID) + accept + "\n"
		}
	}
	return out
}

// scopeFlag is --project for a project, else nothing.
func scopeFlag(project string) string {
	if project == "" {
		return ""
	}
	return " --project " + coach.ShellQuote(project)
}

// givenFlags are those of names that were given to this command, as they were.
func givenFlags(fs *flag.FlagSet, names ...string) string {
	out := ""
	fs.Visit(func(f *flag.Flag) {
		if slices.Contains(names, f.Name) {
			out += " --" + f.Name + " " + coach.ShellQuote(f.Value.String())
		}
	})
	return out
}

// fillFacets is what to do about the sessions of a week that have no facets: the
// command that fills them, or why this week cannot be used. A global line is
// counted from the saved week, so the command saves that again, from what is on
// disk now. It is only given when nothing saved would be lost by that.
func fillFacets(fs *flag.FlagSet, p store.Paths, cfg store.Config, project string, saved snapshot.Snapshot, now time.Time) string {
	unusable := func(format string, args ...any) string {
		return "this week cannot be used: " + fmt.Sprintf(format, args...)
	}
	day, err := time.Parse("2006-01-02", saved.Window.Label)
	if err != nil {
		return unusable("%q is not a day", saved.Window.Label)
	}
	disk, err := window.Load(p)
	if err != nil {
		return unusable("%v", err)
	}
	// The window --end selects, which is whole days.
	again := disk.Select(window.Options{Days: 7, End: day.Add(24*time.Hour - time.Second), Config: cfg, Project: project})
	var need []model.Session
	for _, s := range again.Substantive {
		if window.NeedsExtraction(s) {
			need = append(need, s)
		}
	}
	if left := len(need) - len(extract.Plan(extract.Options{Paths: p, Sessions: need, All: true}).Items); left > 0 {
		return unusable("facets cannot be made for %d of its sessions, since the transcript is gone or empty", left)
	}
	if project == "" {
		if why := savedLoss(p, cfg, disk, saved, again); why != "" {
			return unusable("%s", why)
		}
		if again.End.After(now) {
			return unusable("its last day is not over, and saving it again takes whole days; try again tomorrow")
		}
	}
	flags := " --days 7 --end " + coach.ShellQuote(saved.Window.Label) + givenFlags(fs, "config", "root")
	out := "to fill them: weekly-insights extract --all" + flags
	if project == "" {
		out += " && weekly-insights aggregate --quiet" + flags
	}
	return out
}

// savedLoss is why saving a week again, with the sessions of again, could lose
// something saved in it, or "". Of what a session holds it compares no totals,
// since one that went on after the save would make up for one that is lost.
func savedLoss(p store.Paths, cfg store.Config, disk window.Loaded, saved snapshot.Snapshot, again window.Result) string {
	o := savedWindow(saved, cfg)
	// A session that started after the save would make up for one that is gone.
	if at, err := time.Parse(time.RFC3339, saved.GeneratedAt); err == nil && at.Before(o.End) {
		o.Start, o.End = disk.Select(o).Start, at
	}
	was, had := disk.Select(o), saved.Sessions
	if gone := had.InWindow - len(was.All); gone > 0 {
		return fmt.Sprintf("%d of the %d sessions saved for it are gone, transcript and metadata", gone, had.InWindow)
	}

	out := 0
	for dir, n := range saved.Projects {
		if cfg.Excluded(dir) {
			out += n
		}
	}
	if out > 0 {
		return fmt.Sprintf("the config now leaves out %d of the %d sessions counted in it", out, had.Substantive)
	}
	if short := had.Substantive - len(was.Substantive); short > 0 {
		return fmt.Sprintf("%d of the %d sessions counted in it are too short by the metadata there is now", short, had.Substantive)
	}

	moved := 0
	for _, m := range was.All {
		if !slices.ContainsFunc(again.All, func(o model.SessionMeta) bool { return o.SessionID == m.SessionID }) {
			moved++
		}
	}
	if moved > 0 {
		return fmt.Sprintf("it was saved during a day, and saving it again takes whole days, which would drop %d of its sessions", moved)
	}

	derived := 0
	for _, s := range was.Substantive {
		if disk.IsDerived(s.Meta.SessionID) {
			derived++
		}
	}
	v := saved.Volume
	v.Messages, v.Hours, v.DaysActive = 0, 0, 0 // a transcript gives these too
	if derived > 0 && (v != snapshot.Volume{} || len(saved.Tools) > 0) {
		return fmt.Sprintf("%d of its sessions have no metadata from /insights, and tool calls, tokens or changed lines saved for it may have come from there", derived)
	}

	quoted, detailed := map[string]bool{}, map[string]bool{}
	for _, c := range saved.UserCorrections {
		quoted[c.Session] = true
	}
	for _, d := range saved.FrictionDetails {
		detailed[d.Session] = true
	}
	lost := 0
	for _, s := range was.Substantive {
		// The facets of /insights hold no corrections.
		id := snapshot.ShortID(s.Meta.SessionID)
		if quoted[id] && window.NeedsExtraction(s) || detailed[id] && s.Facets == nil {
			lost++
		}
	}
	if lost > 0 {
		return fmt.Sprintf("the facets of %d of its sessions are gone, and what is saved from them would be lost", lost)
	}

	if _, read := failures.CollectCounted(p, was.Substantive); saved.Failures != nil && saved.Failures.Total > 0 && read < len(was.Substantive) {
		return fmt.Sprintf("%d of its transcripts are gone, and failed calls saved for it may be in them", len(was.Substantive)-read)
	}
	return ""
}

// ownCommands is what to run next for the tracked lines that need it: for one
// that is not found, the commands that track it as it is now and stop looking
// for the old words, and for a correction whose last week has facets missing,
// what to do about them.
func ownCommands(fs *flag.FlagSet, p store.Paths, cfg store.Config, project string, own []coach.Verdict, now time.Time) string {
	scope := scopeFlag(project)
	flags := scope + givenFlags(fs, "config", "root", "claude-dir")
	out := ""
	for _, v := range own {
		if v.NeedsFacets != "" {
			week := snapshot.Snapshot{Window: snapshot.Window{Label: v.NeedsFacets}}
			if project == "" {
				// One that cannot be read has no label, and so gets no command.
				week, _ = snapshot.LoadWindow(p, v.NeedsFacets, 7)
			}
			out += "unmeasurable, facets are missing; " + fillFacets(fs, p, cfg, project, week, now) + "\n"
		}
		if v.Outcome == coach.OutcomeNotFound {
			out += "not found, edited or taken out; to start again: weekly-insights coach track --line 'THE LINE NOW' --for " +
				coach.ShellQuote(v.Title) + flags + "\n  and to stop looking for the old one: weekly-insights coach untrack " + v.ID + scope + "\n"
		}
	}
	return out
}

// runCoachCheck judges every active applied record and appends the verdicts.
func runCoachCheck(p store.Paths, cfg store.Config, reports, claudeDir string, now time.Time) ([]coach.Verdict, error) {
	recs, active, files, err := readSettled(reports, func() ([]coach.Record, error) { return coach.Records(reports) }, coach.Active, globalFiles(claudeDir))
	if err != nil || len(active) == 0 {
		return nil, err
	}
	fillChanges(reports, active)
	vs, err := judgeGlobal(p, cfg, files, active, now)
	if err != nil {
		return nil, err
	}
	if err := coach.AppendChecks(reports, vs); err != nil {
		return vs, err
	}
	all, err := coach.AllVerdicts(reports)
	coach.AddEarlierWords(vs, recs, all)
	return vs, err
}

// runOwnCheck judges the lines the person tracks, in one project or in the
// global CLAUDE.md, and saves the verdicts apart from those on fixes.
func runOwnCheck(p store.Paths, cfg store.Config, reports, claudeDir, project string, now time.Time) ([]coach.Verdict, error) {
	read := globalFiles(claudeDir)
	if project != "" {
		read = targetFiles
	}
	_, active, files, err := readSettled(reports, func() ([]coach.Record, error) { return coach.TrackedRecords(reports, project) }, coach.ActiveTracked, read)
	if err != nil || len(active) == 0 {
		return nil, err
	}
	var vs []coach.Verdict
	if project != "" {
		vs, err = judgeProject(p, cfg, loadedOnce(p), files, active, now)
	} else {
		vs, err = judgeGlobal(p, cfg, files, active, now)
	}
	if err != nil {
		return nil, err
	}
	return vs, coach.AppendTrackedChecks(reports, vs)
}

// filesOf is what a record is judged by: the files it was applied to.
type filesOf func(coach.Record) coach.Files

// readSettled loads records and reads the files the active ones are judged by,
// while no coach command writes: a fix that one takes out in between would look
// as if the person had removed it.
func readSettled(reports string, load func() ([]coach.Record, error), activeOf func([]coach.Record) []coach.Record,
	read func([]coach.Record) (filesOf, error)) (recs, active []coach.Record, files filesOf, err error) {
	err = coach.Settled(reports, func() error {
		if recs, err = load(); err != nil {
			return err
		}
		if active = activeOf(recs); len(active) == 0 {
			return nil
		}
		files, err = read(active)
		return err
	})
	return recs, active, files, err
}

func globalFiles(claudeDir string) func([]coach.Record) (filesOf, error) {
	return func([]coach.Record) (filesOf, error) {
		files, _, err := readClaudeFiles(claudeDir)
		return func(coach.Record) coach.Files { return files }, err
	}
}

// targetFiles reads the file each project fix was applied to.
func targetFiles(recs []coach.Record) (filesOf, error) {
	files := map[string]coach.Files{}
	for _, rec := range recs {
		f, err := targetFile(rec)
		if err != nil {
			return nil, err
		}
		files[rec.Target] = f
	}
	return func(rec coach.Record) coach.Files { return files[rec.Target] }, nil
}

// judgeGlobal judges records against the saved snapshots.
func judgeGlobal(p store.Paths, cfg store.Config, files filesOf, recs []coach.Record, now time.Time) ([]coach.Verdict, error) {
	snaps, err := snapshot.List(p)
	if err != nil {
		return nil, err
	}
	calls := savedCalls(p, cfg)
	vs := make([]coach.Verdict, 0, len(recs))
	for _, rec := range recs {
		v := coach.Check(rec, snaps, calls, files(rec))
		v.CheckedAt = now
		vs = append(vs, v)
	}
	return vs, nil
}

// savedCalls reads the failed calls of a saved snapshot's window, once each.
func savedCalls(p store.Paths, cfg store.Config) func(snapshot.Snapshot) coach.Calls {
	cache := map[string]coach.Calls{}
	return func(s snapshot.Snapshot) coach.Calls {
		key := fmt.Sprintf("%s/%d", s.Window.Label, s.Window.Days)
		if c, ok := cache[key]; ok {
			return c
		}
		// On an error r is empty, so every saved session counts as not read.
		r, _ := window.Select(p, savedWindow(s, cfg))
		fs, read := collectFailures(p, r.Substantive)
		cache[key] = coach.Calls{Failures: fs, Read: read, Sessions: len(r.Substantive) + goneSessions(s, r)}
		return cache[key]
	}
}

// goneSessions is at most how many sessions saved in s are not in r because
// their metadata is gone as well. Sessions the config leaves out by now are
// still in r.All, so on their own they are not taken for gone.
func goneSessions(s snapshot.Snapshot, r window.Result) int {
	return max(0, min(s.Sessions.InWindow-len(r.All), s.Sessions.Substantive-len(r.Substantive)))
}

// savedWindow selects the sessions of a saved snapshot's window again.
func savedWindow(s snapshot.Snapshot, cfg store.Config) window.Options {
	end, err := time.Parse(time.RFC3339, s.Window.End)
	if err != nil {
		d, _ := time.Parse("2006-01-02", s.Window.Label)
		end = d.Add(24*time.Hour - time.Second)
	}
	return window.Options{Days: s.Window.Days, End: end, Config: cfg}
}

// fixWindow selects the sessions of a project fix's window that ends at end.
func fixWindow(rec coach.Record, end time.Time, cfg store.Config) window.Options {
	return window.Options{Days: rec.WindowDays(), End: end, Config: cfg, Project: rec.Project}
}

// runCoachCheckProject judges every active fix applied to one project against
// that project's own windows, built in memory from its sessions only, and
// appends the verdicts to the project's checks.jsonl. The file read is the
// target each record names; DIR is not resolved again, and nothing global is
// read or written. It reads session metadata only through sel.
func runCoachCheckProject(p store.Paths, cfg store.Config, sel selectFunc, reports, project string, now time.Time) ([]coach.Verdict, error) {
	recs, active, files, err := readSettled(reports, func() ([]coach.Record, error) { return coach.ProjectRecords(reports, project) }, coach.Active, targetFiles)
	if err != nil {
		return nil, err
	}
	vs, err := judgeProject(p, cfg, sel, files, active, now)
	if err != nil {
		return nil, err
	}
	if err := coach.AppendProjectChecks(reports, project, vs); err != nil {
		return vs, err
	}
	all, err := coach.AllProjectVerdicts(reports, project)
	coach.AddEarlierWords(vs, recs, all)
	return vs, err
}

// judgeProject judges records of one project against its own windows.
func judgeProject(p store.Paths, cfg store.Config, sel selectFunc, files filesOf, recs []coach.Record, now time.Time) ([]coach.Verdict, error) {
	w := projectWindows{p: p, cfg: cfg, sel: sel, built: map[string]builtWindow{}}
	vs := []coach.Verdict{}
	for _, rec := range recs {
		v, err := checkProjectFix(rec, files(rec), now, w.calls, func(end time.Time) (snapshot.Snapshot, error) { return w.build(rec, end) })
		if err != nil {
			return nil, err
		}
		v.CheckedAt, v.Project = now, rec.Project
		vs = append(vs, v)
	}
	return vs, nil
}

// projectWindows builds the windows of one project, each once.
type projectWindows struct {
	p     store.Paths
	cfg   store.Config
	sel   selectFunc
	built map[string]builtWindow
}

type builtWindow struct {
	snap  snapshot.Snapshot
	calls coach.Calls
}

func windowKey(label string, days int) string { return fmt.Sprintf("%s/%d", label, days) }

// calls is the failed calls of a window that was built.
func (w projectWindows) calls(s snapshot.Snapshot) coach.Calls {
	return w.built[windowKey(s.Window.Label, s.Window.Days)].calls
}

// build is the window of rec's project that ends at end.
func (w projectWindows) build(rec coach.Record, end time.Time) (snapshot.Snapshot, error) {
	days := rec.WindowDays()
	k := windowKey(end.Format("2006-01-02"), days)
	if b, ok := w.built[k]; ok {
		return b.snap, nil
	}
	r, err := w.sel(fixWindow(rec, end, w.cfg))
	if err != nil {
		return snapshot.Snapshot{}, err
	}
	fs, read := collectFailures(w.p, r.Substantive)
	w.built[k] = builtWindow{projectSnapshot(w.p, days, r, fs), coach.Calls{Failures: fs, Read: read, Sessions: len(r.Substantive)}}
	return w.built[k].snap, nil
}

// checkProjectFix judges one project record. snap builds the project's window
// ending at a time, and calls returns the failed calls of one it built.
func checkProjectFix(rec coach.Record, files coach.Files, now time.Time, calls func(snapshot.Snapshot) coach.Calls,
	snap func(end time.Time) (snapshot.Snapshot, error)) (coach.Verdict, error) {
	base, after, err := coach.ProjectWindowEnds(rec, now)
	if err != nil {
		return coach.Verdict{ID: rec.ID, Rule: rec.Rule, Title: rec.Title, AppliedAt: rec.Since(), Reworded: rec.RewordedAt != nil,
			Outcome: coach.OutcomeUnmeasurable, Reason: err.Error()}, nil
	}
	var snaps []snapshot.Snapshot
	for _, end := range append([]time.Time{base}, after...) {
		s, err := snap(end)
		if err != nil {
			return coach.Verdict{}, err
		}
		snaps = append(snaps, s)
	}
	return coach.Check(rec, snaps, calls, files), nil
}

// targetFile reads the file a project fix was applied to, empty when it is gone.
func targetFile(rec coach.Record) (coach.Files, error) {
	md, err := os.ReadFile(rec.Target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return coach.Files{}, err
	}
	return coach.Files{ClaudeMD: string(md)}, nil
}

// fillChanges completes records written before apply kept the change text,
// from the proposals files that still name their IDs.
func fillChanges(reports string, recs []coach.Record) {
	names, _ := filepath.Glob(filepath.Join(reports, "coach", "proposals-*.json"))
	for i := range recs {
		for _, n := range names {
			if recs[i].Change != "" {
				break
			}
			res, _, err := coach.LoadProposals(reports, n)
			if err != nil {
				continue
			}
			for _, pr := range res.Proposals {
				if pr.ID == recs[i].ID {
					recs[i].Title, recs[i].Change = pr.Title, pr.Change
					if recs[i].Days == 0 {
						recs[i].Days = coach.DaysOf(n)
					}
				}
			}
		}
	}
}
