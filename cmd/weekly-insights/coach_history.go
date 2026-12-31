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
	"strconv"
	"strings"
	"syscall"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/report"
)

// cmdCoachHistory is `coach history`: the track record of every applied fix
// and every kind of fix, read from coach/applied.jsonl, coach/checks.jsonl
// and the proposals files. With --project it reads that project's lines and
// files instead, and with --projects those of every project. The lines the
// person tracks come apart, after the fixes. It writes nothing anywhere.
func cmdCoachHistory(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach history", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the history as JSON")
	projectFlag := fs.String("project", "", "show the fixes applied to DIR/CLAUDE.md instead of the global ones")
	projects := fs.Bool("projects", false, "show the fixes applied to any project, and each kind of fix summed over them")
	asHTML := fs.Bool("html", false, "with an ID, print the fix's story as a standalone page with a chart")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *projects && *asHTML {
		return errors.New(htmlNeedsID)
	}
	if *projects {
		return projectsHistory(w, fs, *asJSON)
	}
	// Flags may stand on either side of the ID.
	var ids []string
	for fs.NArg() > 0 {
		ids = append(ids, fs.Arg(0))
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return err
		}
	}
	if *projects {
		return errors.New("--projects shows every project and takes no ID: use coach history <id> --project DIR for one project's fix")
	}
	if err := checkProjectFlag(fs); err != nil {
		return err
	}
	if len(ids) > 1 {
		return errors.New("usage: weekly-insights coach history [<id>] [--project DIR] [--json], or coach history --projects [--json]: one ID at a time")
	}
	if *asHTML && len(ids) == 0 {
		return errors.New(htmlNeedsID)
	}
	if *asHTML && *asJSON {
		return errors.New("--html prints a page and --json prints data: use one of them")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	reports := filepath.Join(home, "claude-weekly-insights")
	var project string
	var h coach.History
	if *projectFlag != "" {
		if project, err = projectDir(*projectFlag, resolveClaudeDir("", home)); err != nil {
			return err
		}
	}
	if len(ids) == 1 {
		return fixStory(w, reports, project, ids[0], *asJSON, *asHTML)
	}
	if project != "" {
		h, err = loadProjectHistory(reports, project)
	} else {
		h, err = loadHistory(reports)
	}
	if err != nil {
		return err
	}
	own, err := coach.OwnLines(reports, project)
	if err != nil {
		return err
	}
	if *asJSON {
		b, err := marshalIndent(struct {
			coach.History
			Yours []coach.OwnLine `json:"yours,omitempty"`
		}{h, own})
		if err != nil {
			return err
		}
		_, err = w.Write(append(b, '\n'))
		return err
	}
	text := coach.HistoryText(h)
	if project != "" {
		text = "project " + project + "\n" + text
		if len(h.Fixes) == 0 {
			text = "no applied fixes for project " + project + "\n"
		}
	}
	text += coach.OwnLinesText(own)
	if slices.ContainsFunc(own, func(l coach.OwnLine) bool { return l.Outcome == coach.OutcomeUnchecked && l.UntrackedAt == nil }) {
		text += "unchecked, for a verdict: weekly-insights coach check" + scopeFlag(project) + "\n"
	}
	_, err = io.WriteString(w, text)
	return err
}

// htmlNeedsID refuses --html where there is no one fix to chart.
const htmlNeedsID = "--html charts one fix's story: use coach history <id> --html"

// fixStory is coach history <id>: everything that happened to one fix, oldest
// first, from the same three kinds of file under reports and nothing else.
// With asHTML it is the same text on a page, under a chart of the events.
func fixStory(w io.Writer, reports, project, id string, asJSON, asHTML bool) error {
	recs, vs, proposed, err := historyParts(reports, project)
	if err != nil {
		return err
	}
	s, ok := coach.BuildStory(recs, vs, proposed, id)
	if !ok {
		return unknownFix(reports, project, id, recs)
	}
	if asJSON {
		b, err := marshalIndent(s)
		if err != nil {
			return err
		}
		_, err = w.Write(append(b, '\n'))
		return err
	}
	text := storyText(s, project)
	if asHTML {
		text = storyPage(s, project, "", "")
	}
	_, err = io.WriteString(w, text)
	return err
}

// storyText is what coach history <id> prints for a story.
func storyText(s coach.Story, project string) string {
	text := coach.StoryText(s)
	if project != "" {
		text = "project " + coach.Printable(project) + "\n" + text
	}
	return text
}

// storyPage is a story as a page: what coach history <id> --html prints, and
// with a back link what the week bundle holds for the fix. There is one
// renderer, so the two differ in that link and nothing else.
func storyPage(s coach.Story, project, backHref, backText string) string {
	page := storyChart(s)
	page.ID, page.Project, page.Text = coach.Printable(s.ID), coach.Printable(project), storyText(s, project)
	page.BackHref, page.BackText = backHref, backText
	return report.StoryHTML(page)
}

// storyChart is the chart of a story: one slot per event in the order the
// text prints them, a point at each check whose latest window has a number,
// and a mark at each apply, rewording and revert. A window with a word in
// place of its number has no point, so it draws as a gap and never a 0.
func storyChart(s coach.Story) report.StoryPage {
	var p report.StoryPage
	for i, e := range s.Events {
		slot, pt := e.Day(), report.StoryPoint{}
		switch e.Kind {
		case coach.EventChecked:
			if label, value, ok := e.Verdict.LatestWindow(); ok {
				slot = coach.Printable(label)
				v, err := strconv.ParseFloat(value, 64)
				pt = report.StoryPoint{Value: v, OK: err == nil}
			}
		case coach.EventApplied:
			label := coach.EventApplied
			if e.Label != "" {
				label += ", from " + coach.Printable(e.Label)
			}
			p.Marks = append(p.Marks, report.StoryMark{Slot: i, Label: label})
		case coach.EventReworded, coach.EventReverted:
			p.Marks = append(p.Marks, report.StoryMark{Slot: i, Label: e.Kind})
		}
		p.Slots, p.Points = append(p.Slots, slot), append(p.Points, pt)
	}
	return p
}

// unknownFix is the error for an ID that no record in scope has. It names the
// IDs in scope that start with it, and where else applied.jsonl has it.
func unknownFix(reports, project, id string, scope []coach.Record) error {
	msg := "no applied fix has the ID " + coach.Printable(id)
	if project != "" {
		msg += " in project " + coach.Printable(project)
	}
	var near []string
	for _, r := range scope {
		if p := coach.Printable(r.ID); strings.HasPrefix(r.ID, id) && !slices.Contains(near, p) {
			near = append(near, p)
		}
	}
	if len(near) > 0 {
		slices.Sort(near)
		msg += "; IDs that start the same: " + strings.Join(near, ", ")
	}
	has := func(rs []coach.Record) bool {
		return slices.ContainsFunc(rs, func(r coach.Record) bool { return r.ID == id })
	}
	if project != "" {
		global, err := coach.Records(reports)
		if err != nil {
			return err
		}
		if has(global) {
			msg += "; a global fix has it: leave out --project"
		}
	}
	dirs, err := coach.RecordedProjects(reports)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		rs, err := coach.ProjectRecords(reports, dir)
		if err != nil {
			return err
		}
		if has(rs) {
			msg += "; a project's fix has it: use --project " + coach.Printable(coach.ShellQuote(dir))
		}
	}
	return errors.New(msg)
}

// projectsHistory is coach history --projects. A project whose files cannot
// be read is printed with its error, and the command then fails at the end.
func projectsHistory(w io.Writer, flags *flag.FlagSet, asJSON bool) error {
	var err error
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "project" {
			err = errors.New("--projects shows every project: leave out --project")
		}
	})
	if err != nil {
		return err
	}
	// Parsing stops at the first argument, so a --project after it was not seen.
	if flags.NArg() > 0 {
		return errors.New("--projects takes no directory: use --project DIR for one project")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	reports := filepath.Join(home, "claude-weekly-insights")
	dirs, err := coach.RecordedProjects(reports)
	if err != nil {
		return err
	}
	unread := 0
	var list []coach.ProjectHistory
	for _, dir := range dirs {
		p := coach.ProjectHistory{Project: dir, Found: dirExists(dir)}
		if h, err := loadProjectHistory(reports, dir); err != nil {
			unread++
			p.Error = err.Error()
		} else {
			p.History = &h
		}
		list = append(list, p)
	}
	all := coach.BuildProjectsHistory(list)
	out := []byte(coach.ProjectsHistoryText(all))
	if asJSON {
		if out, err = marshalIndent(all); err != nil {
			return err
		}
		out = append(out, '\n')
	}
	if _, err := w.Write(out); err != nil {
		return err
	}
	if unread > 0 {
		return fmt.Errorf("the history of %d of %d projects could not be read", unread, len(dirs))
	}
	return nil
}

// dirExists is false only when dir is known to be gone or not a directory. An
// error such as a denied permission says nothing either way.
func dirExists(dir string) bool {
	fi, err := os.Stat(dir)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR)
	}
	return fi.IsDir()
}

// loadHistory reads the three coach files under reports and builds the
// history. Records written before apply kept the change text get it from the
// proposals files, as coach check does.
func loadHistory(reports string) (coach.History, error) {
	recs, vs, proposed, err := historyParts(reports, "")
	if err != nil {
		return coach.History{}, err
	}
	return coach.BuildHistory(recs, vs, proposed), nil
}

// loadProjectHistory is loadHistory for one project's fixes, from that
// project's records, verdicts and proposals files only.
func loadProjectHistory(reports, project string) (coach.History, error) {
	recs, vs, proposed, err := historyParts(reports, project)
	if err != nil {
		return coach.History{}, err
	}
	return coach.BuildHistory(recs, vs, proposed), nil
}

// historyParts is what a history is built from: the records, every verdict
// and the weeks each ID was proposed, global ones for an empty project, else
// that project's.
func historyParts(reports, project string) ([]coach.Record, []coach.Verdict, map[string][]string, error) {
	if project != "" {
		recs, err := coach.ProjectRecords(reports, project)
		if err != nil {
			return nil, nil, nil, err
		}
		vs, err := coach.AllProjectVerdicts(reports, project)
		if err != nil {
			return nil, nil, nil, err
		}
		proposed, err := coach.ProjectProposedWeeks(reports, project)
		return recs, vs, proposed, err
	}
	recs, err := coach.Records(reports)
	if err != nil {
		return nil, nil, nil, err
	}
	fillChanges(reports, recs)
	vs, err := coach.AllVerdicts(reports)
	if err != nil {
		return nil, nil, nil, err
	}
	proposed, err := coach.ProposedWeeks(reports)
	return recs, vs, proposed, err
}
