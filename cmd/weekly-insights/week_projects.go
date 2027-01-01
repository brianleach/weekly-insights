package main

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/report"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// outcomesWorstFirst is the order the project-check reason counts them in.
var outcomesWorstFirst = []string{coach.OutcomeRegressed, coach.OutcomeRemoved, coach.OutcomeEdited, coach.OutcomeUnmeasurable,
	coach.OutcomeNotYet, coach.OutcomeHolding, coach.OutcomeStuck}

// weekProjectCheck is `coach check --project` for every project with a fix
// still applied. It returns one section per project, a one-line reason, and
// the first project's error; an error in one project never stops the rest. A
// project whose directory is gone is not judged and gets no verdict line: an
// unmounted disk is not a removed fix, and a removed verdict counts against
// the kind of fix from then on.
func weekProjectCheck(p store.Paths, cfg store.Config, sel selectFunc, saved savedFunc, reports string, now time.Time) ([]coach.ProjectSection, string, error) {
	dirs, err := coach.AppliedProjects(reports)
	if err != nil {
		return nil, "listing applied project fixes", err
	}
	if len(dirs) == 0 {
		return nil, "skipped: no applied project fixes", nil
	}
	var sections []coach.ProjectSection
	var firstErr error
	checked, gone, fixes := 0, 0, 0
	outcomes := map[string]int{}
	for _, dir := range dirs {
		if !dirExists(dir) {
			gone++
			sections = append(sections, coach.ProjectSection{Dir: dir, NotJudged: "directory not found, not judged"})
			continue
		}
		vs, err := runCoachCheckProject(p, cfg, sel, saved, reports, dir, now)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", dir, err)
			}
			sections = append(sections, coach.ProjectSection{Dir: dir, NotJudged: "check failed: " + err.Error()})
			continue
		}
		checked++
		fixes += len(vs)
		for _, v := range vs {
			outcomes[v.Outcome]++
		}
		sections = append(sections, coach.ProjectSection{Dir: dir, Verdicts: vs})
	}
	notFound := ""
	if gone > 0 {
		notFound = "; " + plural(gone, "directory", "directories") + " not found"
	}
	if firstErr != nil {
		return sections, fmt.Sprintf("%d of %d projects checked%s", checked, len(dirs), notFound), firstErr
	}
	if fixes == 0 {
		return sections, "no fixes judged" + notFound, nil
	}
	var counts []string
	for _, o := range outcomesWorstFirst {
		if n := outcomes[o]; n > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n, o))
		}
	}
	return sections, fmt.Sprintf("%s in %s: %s%s", plural(fixes, "fix", "fixes"),
		plural(checked, "project", "projects"), strings.Join(counts, ", "), notFound), nil
}

// projectsSteps is the project-check and projects steps and the page they
// share.
type projectsSteps struct {
	checked     []coach.ProjectSection
	checkReason string
	checkErr    error
	rankReason  string
	rankErr     error
	// page is empty when there is nothing to show.
	page string
}

// runWeekProjects judges every applied project fix, then ranks the window's
// projects as coach --projects does, so a fix that just regressed is already
// suggested again. The numbers are then those of the saved weeks where there are
// any, see savedCounts. Either half can fail and leave the other's on the page.
// All session metadata comes through sel. o.End is the window's end.
//
// Project fixes and their history are under the home directory, where coach
// apply records them, whatever --out is.
func runWeekProjects(p store.Paths, o window.Options, sel selectFunc, home, title, flags string, now time.Time) projectsSteps {
	reports := filepath.Join(home, "claude-weekly-insights")
	var w projectsSteps
	// The check and the page read the saved weeks once between them.
	saved := savedOnce(p)
	w.checked, w.checkReason, w.checkErr = weekProjectCheck(p, o.Config, sel, saved, reports, now)

	rep, err := coachProjectsRun(p, o, sel, home, resolveClaudeDir("", home), reports, true)
	savedCounts(rep.Projects, o.Days, saved)
	empty := len(rep.Projects) == 0 && len(rep.Outside) == 0
	page := coach.ProjectsPage{Title: title, Projects: rep.Projects, MinRanked: minRankedSessions, Checked: w.checked, Flags: flags}
	judged := false
	for _, s := range w.checked {
		judged = judged || len(s.Verdicts) > 0
	}
	show := !empty || len(w.checked) > 0
	switch {
	case err != nil:
		w.rankReason, w.rankErr, page.NotRanked = "ranking projects", err, err.Error()
		show = judged || (w.checkErr == nil && len(w.checked) > 0)
	case empty && show:
		w.rankReason = "no sessions in this window, applied fixes only"
	case empty:
		w.rankReason = "skipped: no sessions in this window"
	default:
		change := 0
		for _, r := range rep.Projects {
			if r.Proposals > 0 {
				change++
			}
		}
		w.rankReason = fmt.Sprintf("%s, %d with something to change; %s", plural(len(rep.Projects), "project", "projects"), change,
			coach.TrendCounts(rep.Projects))
		w.rankErr = rep.unread()
	}
	if w.checkErr != nil && len(w.checked) == 0 {
		page.NotChecked = w.checkErr.Error()
	}
	if len(rep.Outside) > 0 {
		n, dirs := rep.outsideText()
		page.Outside = plural(n, "session", "sessions") + ": " + dirs
	}
	if show {
		page.History = projectHistories(rep.Projects, o.Days, saved)
		page.HistoryHead = "<style>" + report.ProjectWeeksSectionCSS + report.KindsSectionCSS + "</style>\n"
		page.HistoryNote = report.ProjectWeeksSectionNote + " " + report.KindsSectionNote
		w.page = coach.ProjectsHTML(page)
	}
	return w
}

// savedCounts gives the rows of a 7 day window, and every window of their trends,
// the numbers of the saved week that ends on the same day, so that they agree with
// the history under them also when transcripts are gone. A window keeps its count
// from disk when that week was not saved or holds no session of the project.
func savedCounts(rows []coach.ProjectRow, days int, saved savedFunc) {
	if days != weekDays || len(rows) == 0 {
		return
	}
	snaps, err := saved()
	if err != nil {
		return
	}
	for i := range rows {
		r := &rows[i]
		weeks, under := projectWeeks(snaps, r.Project)
		windows := slices.Clone(r.Trend.Windows)
		for j := range windows {
			w := &windows[j]
			// NewTrend sets a rate and never clears one.
			w.AvoidablePerSession = nil
			at := slices.IndexFunc(weeks, func(s snapshot.Snapshot) bool { return s.Window.Label == w.End[:len(labelDate)] })
			if at < 0 {
				continue
			}
			c := addUp(weeks[at].ByProject, under)
			if c.Sessions <= 0 {
				continue
			}
			w.Sessions, w.SessionsRead, w.Avoidable = c.Sessions, c.TranscriptsRead, c.Avoidable
			if j < len(windows)-1 {
				continue
			}
			r.Sessions, r.Failures, r.Avoidable = c.Sessions, c.Failed, c.Avoidable
			r.Ranked, r.Rate = c.TranscriptsRead >= minRankedSessions, 0
			if c.TranscriptsRead > 0 {
				r.Rate = float64(c.Avoidable) / float64(c.TranscriptsRead)
			}
			r.AvoidablePerSession = math.Round(r.Rate*100) / 100
		}
		r.Trend = coach.NewTrend(windows, minRankedSessions, days)
	}
	slices.SortFunc(rows, worstFirst)
}

// projectHistories is each project of a 7 day window over every saved week of 7
// days, as report --project gives it, and what went wrong in it, as with --kinds,
// by project. One without a session in any
// saved week has none, and neither has any when the window is of another length
// or the saved weeks cannot be listed: the page then shows the project's last
// windows, as it did before there was a history.
func projectHistories(rows []coach.ProjectRow, days int, saved savedFunc) map[string]string {
	if days != weekDays || len(rows) == 0 {
		return nil
	}
	snaps, err := saved()
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, r := range rows {
		if h, _, found := projectHistory(snaps, r.Project); found {
			out[r.Project] = report.ProjectWeeksSection(h) + report.KindsSection(projectKinds(snaps, r.Project, h))
		}
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		many = one
	}
	return fmt.Sprintf("%d %s", n, many)
}
