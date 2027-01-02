package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/report"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
	"github.com/brianleach/weekly-insights/internal/window"
)

// countSession adds one session, and the failed calls found in its transcript
// when that was read, to the counts of its path.
func countSession(c snapshot.ProjectCounts, s model.Session, found []failures.Failure, read int) snapshot.ProjectCounts {
	if c.Sessions == 0 {
		c.Known, c.FacetSource, c.Friction = map[string]int{}, map[string]int{}, map[string]int{}
	}
	c.Sessions++
	c.TranscriptsRead += read
	c.Failed += len(found)
	c.Avoidable += avoidable(found)
	for _, f := range found {
		switch {
		case f.Class == failures.ClassHarnessRule:
			c.Known[f.Class+"/"+f.Detail]++
		case f.ShellSignature != "":
			c.Known[f.Class+"/"+f.ShellSignature]++
		}
	}
	if s.Facets != nil {
		c.FacetSource[s.FacetSource]++
		for raw, n := range s.Facets.FrictionCounts {
			if n > 0 {
				c.Friction[taxonomy.NormFriction(raw)] += n
			}
		}
	}
	return c
}

// projectRows is the projects table of a saved week, in the order of coach
// --projects, with the sessions in no project last. prev is the week the report
// compares with. Paths are grouped here and not when the week is saved, so that
// one repository is one row in every week.
func projectRows(cur snapshot.Snapshot, prev *snapshot.Snapshot, home, claudeDir string) []report.ProjectRow {
	homes, claudes := spellings(home), spellings(claudeDir)
	paths := slices.Collect(maps.Keys(cur.ByProject))
	dirs, outside := window.Projects(paths, homes, claudes)

	compared := prev != nil && prev.Window.Days == cur.Window.Days
	var before map[string]snapshot.ProjectCounts
	if compared {
		before = prev.ByProject
	}
	row := func(name string, belongs func(path string) bool) (coach.ProjectRow, report.ProjectRow) {
		c := addUp(cur.ByProject, belongs)
		out := report.ProjectRow{Project: name, Sessions: strconv.Itoa(c.Sessions),
			Read:   fmt.Sprintf("%d of %d", c.TranscriptsRead, c.Sessions),
			Failed: strconv.Itoa(c.Failed), Avoidable: strconv.Itoa(c.Avoidable), Rate: avoidableRate(c)}
		rank := coach.ProjectRow{Project: name, Sessions: c.Sessions, Ranked: c.TranscriptsRead >= minRankedSessions}
		if c.TranscriptsRead == 0 {
			out.Read, out.Failed, out.Avoidable = fmt.Sprintf("none of %d", c.Sessions), notKnown, notKnown
		} else {
			rank.Rate = float64(c.Avoidable) / float64(c.TranscriptsRead)
		}
		switch last := addUp(before, belongs); {
		case !compared:
			out.LastWeek = "not compared"
		case before == nil:
			out.LastWeek = "not saved"
		case last.Sessions == 0:
			out.LastWeek = "no sessions"
		default:
			out.LastWeek = avoidableRate(last)
		}
		return rank, out
	}

	type ranked struct {
		rank coach.ProjectRow
		row  report.ProjectRow
	}
	var all []ranked
	for _, dir := range dirs {
		rank, r := row(dir, func(path string) bool { return window.Under(path, dir) })
		r.Project = coach.Printable(dir)
		all = append(all, ranked{rank, r})
	}
	slices.SortFunc(all, func(a, b ranked) int { return worstFirst(a.rank, b.rank) })
	var out []report.ProjectRow
	for _, r := range all {
		out = append(out, r.row)
	}

	// What of the week before was in no project, seen with the paths of both.
	_, both := window.Projects(slices.AppendSeq(paths, maps.Keys(before)), homes, claudes)
	outside = append(outside, both...)
	inNone := func(path string) bool {
		return slices.Contains(outside, filepath.Clean(path)) &&
			!slices.ContainsFunc(dirs, func(dir string) bool { return window.Under(path, dir) })
	}
	if addUp(cur.ByProject, inNone).Sessions > 0 {
		_, r := row(noProject, inNone)
		out = append(out, r)
	}
	return out
}

// addUp is the counts of the paths that belong. Its maps are never nil and are
// not those of week, so the caller may add to them.
func addUp(week map[string]snapshot.ProjectCounts, belongs func(path string) bool) snapshot.ProjectCounts {
	sum := snapshot.ProjectCounts{Known: map[string]int{}, FacetSource: map[string]int{}, Friction: map[string]int{}}
	add := func(to, from map[string]int) {
		for k, n := range from {
			to[k] += n
		}
	}
	for path, c := range week {
		if !belongs(path) {
			continue
		}
		sum.Sessions += c.Sessions
		sum.TranscriptsRead += c.TranscriptsRead
		sum.Failed += c.Failed
		sum.Avoidable += c.Avoidable
		add(sum.Known, c.Known)
		add(sum.FacetSource, c.FacetSource)
		add(sum.Friction, c.Friction)
	}
	return sum
}

const (
	notKnown  = "not known"
	noProject = "(no project)" // the row of the sessions in no project
)

// avoidableRate is the avoidable failed calls per session read, or the word for
// why there is no such rate.
func avoidableRate(c snapshot.ProjectCounts) string {
	switch {
	case c.TranscriptsRead == 0:
		return notKnown
	case c.TranscriptsRead < minRankedSessions:
		return "-"
	}
	return fmt.Sprintf("%.2f", float64(c.Avoidable)/float64(c.TranscriptsRead))
}
