package main

import (
	"os"
	"slices"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// showAfter finds what a fix is about in every session since it was applied,
// in the windows coach check judges it on and in the days they leave out. It
// writes nothing.
func showAfter(p store.Paths, cfg store.Config, reports, claudeDir, project, id string, now time.Time) (coach.After, error) {
	rec, err := coach.AppliedFix(reports, project, id)
	if err != nil {
		return coach.After{}, err
	}
	sel := loadedOnce(p)
	var files coach.Files
	var verdicts map[string]coach.Verdict
	var judged []coach.AfterGroup
	add := func(o window.Options, saved *snapshot.Snapshot) error {
		r, err := sel(o)
		if err != nil {
			return err
		}
		g, err := afterGroup(p, rec, coach.GroupJudged, r, saved, nil)
		judged = append(judged, g)
		return err
	}
	if project != "" {
		if files, err = targetFile(rec); err != nil {
			return coach.After{}, err
		}
		if verdicts, err = coach.LatestProjectVerdicts(reports, project); err != nil {
			return coach.After{}, err
		}
		_, ends, err := coach.ProjectWindowEnds(rec, now)
		if err != nil {
			return coach.After{}, err
		}
		// The windows as the check counts them, so that the count beside what is
		// found on disk is the one it prints.
		w := newProjectWindows(p, cfg, sel, savedOnce(p))
		for _, end := range ends {
			c, err := w.counted(rec, end, false)
			if err != nil {
				return coach.After{}, err
			}
			g, err := afterGroup(p, rec, coach.GroupJudged, c.disk.r, &c.snap, &c)
			judged = append(judged, g)
			if err != nil {
				return coach.After{}, err
			}
		}
	} else {
		recs := []coach.Record{rec}
		fillChanges(reports, recs)
		rec = recs[0]
		if files, _, err = readClaudeFiles(claudeDir); err != nil {
			return coach.After{}, err
		}
		if verdicts, err = coach.LatestVerdicts(reports); err != nil {
			return coach.After{}, err
		}
		snaps, err := snapshot.List(p)
		if err != nil {
			return coach.After{}, err
		}
		_, after := coach.JudgedWindows(rec, snaps)
		for i, s := range after {
			if err := add(savedWindow(s, cfg), &after[i]); err != nil {
				return coach.After{}, err
			}
		}
	}
	a := coach.After{Record: rec}
	a.Present, a.Gone = coach.StillPresent(rec, files)
	// A verdict from before the latest apply or rewording is about other words.
	if v, ok := verdicts[id]; ok && !v.CheckedAt.Before(rec.Since()) {
		a.Verdict = &v
	}

	between := func(kind coach.GroupKind, start, end time.Time) error {
		r, err := sel(window.Options{Start: start, End: end, Config: cfg, Project: project})
		if err != nil {
			return err
		}
		g, err := afterGroup(p, rec, kind, r, nil, nil)
		if err == nil && (kind == coach.GroupOpen || g.Sessions > 0) {
			a.Groups = append(a.Groups, g)
		}
		return err
	}
	g, err := ranOn(p, rec, cfg, sel, now)
	if err != nil {
		return a, err
	}
	if len(g.Moments)+len(g.Repeats) > 0 {
		a.Groups = append(a.Groups, g)
	}
	from := rec.Since()
	for _, g := range judged {
		// Selection includes both ends, and a window's belong to the window.
		if err := between(coach.GroupBetween, from, g.Start.Add(-1)); err != nil {
			return a, err
		}
		a.Groups = append(a.Groups, g)
		from = g.End.Add(1)
	}
	if !from.After(now) {
		err = between(coach.GroupOpen, from, now)
	}
	return a, err
}

// afterGroup finds what rec is about in the sessions of r. saved is the
// snapshot coach check reads for the window; without one it builds the
// window's snapshot from the sessions, and so does this. counted is a window of
// a project as the check counts it, which may be from the saved week.
func afterGroup(p store.Paths, rec coach.Record, kind coach.GroupKind, r window.Result, saved *snapshot.Snapshot, counted *countedWindow) (coach.AfterGroup, error) {
	var fails []failures.Failure
	read := 0
	if counted != nil {
		fails, read = counted.disk.calls.Failures, counted.disk.calls.Read
	} else {
		fails, read = failures.CollectCounted(p, r.Substantive)
	}
	disk := projectSnapshot(p, rec.WindowDays(), r, fails)
	snap := disk
	if saved != nil {
		snap = *saved
	}
	measure := func(s snapshot.Snapshot) (coach.WeekCount, error) {
		return coach.Measure(rec, s, func(snapshot.Snapshot) []failures.Failure { return fails })
	}
	g := coach.AfterGroup{Kind: kind, Start: r.Start, End: r.End, Read: read, Facets: snap.Sessions.WithFacets,
		// A session whose metadata is gone as well is only in the snapshot.
		Sessions: max(snap.Sessions.Substantive, len(r.Substantive))}
	count, err := measure(snap)
	if counted != nil {
		count, err = coach.Measure(rec, counted.snap, func(snapshot.Snapshot) []failures.Failure { return counted.calls.Failures })
		// Sessions that are gone whole are in no snapshot of the files left.
		g.Sessions += counted.loss.Gone
		g.Gap = counted.loss.Gap
	}
	if err != nil {
		return g, err
	}
	if kind == coach.GroupJudged {
		g.Count = &count
	}
	about := rec.Proposal()
	label, err := coach.FrictionLabel(about)
	if err != nil {
		return g, err
	}
	if label != "" {
		now, err := measure(disk)
		if err != nil {
			return g, err
		}
		g.Rate, g.Facets = now.Rate, disk.Sessions.WithFacets
		for _, s := range r.Substantive {
			if s.Facets != nil && snapshot.FrictionCount(s.Facets, label) > 0 {
				g.Repeats = append(g.Repeats, showSession(p, about, s.Meta.SessionID, p.TranscriptPath(s.Meta.SessionID), s.Meta, label))
			}
		}
		return g, nil
	}
	if rec.Rule == coach.RuleCorrection {
		quotes, err := coach.RepeatedQuotes(rec, snap)
		if err != nil {
			return g, err
		}
		for _, s := range r.Substantive {
			short := snapshot.ShortID(s.Meta.SessionID)
			if quotes[short] == nil {
				continue
			}
			about.Evidence.Quotes = quotes[short]
			g.Repeats = append(g.Repeats, showSession(p, about, s.Meta.SessionID, p.TranscriptPath(s.Meta.SessionID), s.Meta, ""))
		}
		for short := range quotes {
			if !slices.ContainsFunc(g.Repeats, func(x coach.ShownSession) bool { return snapshot.ShortID(x.ID) == short }) {
				g.Lost = append(g.Lost, short)
			}
		}
		slices.Sort(g.Lost)
		return g, nil
	}
	match, err := coach.MomentMatch(about)
	if err != nil {
		return g, err
	}
	for _, s := range r.Substantive {
		ms, err := failures.Moments(p.TranscriptPath(s.Meta.SessionID), s.Meta.SessionID, match)
		if err != nil {
			g.Lost = append(g.Lost, snapshot.ShortID(s.Meta.SessionID))
			continue
		}
		g.Moments = append(g.Moments, ms...)
	}
	return g, nil
}

// ranOn is what the sessions that began before rec.Since did after it. A
// window counts a session where it began, so these are in none. Friction has
// no time of its own, so none of it is known to be from after the apply.
func ranOn(p store.Paths, rec coach.Record, cfg store.Config, sel selectFunc, now time.Time) (coach.AfterGroup, error) {
	if label, _ := coach.FrictionLabel(rec.Proposal()); label != "" {
		return coach.AfterGroup{}, nil
	}
	at := rec.Since()
	r, err := sel(window.Options{Start: time.Unix(0, 0), End: at.Add(-1), Config: cfg, Project: rec.Project})
	if err != nil {
		return coach.AfterGroup{}, err
	}
	// A transcript not written to since the apply holds nothing from after it.
	still := r.Substantive[:0]
	for _, s := range r.Substantive {
		if fi, err := os.Stat(p.TranscriptPath(s.Meta.SessionID)); err == nil && !fi.ModTime().Before(at) {
			still = append(still, s)
		}
	}
	r.Substantive = still
	g, err := afterGroup(p, rec, coach.GroupRanOn, r, nil, nil)
	if err != nil {
		return g, err
	}
	g.Start, g.End = at, now
	g.Moments = slices.DeleteFunc(g.Moments, func(m failures.Moment) bool { return m.At.Before(at) })
	for i := range g.Repeats {
		x := &g.Repeats[i]
		x.Turns = slices.DeleteFunc(x.Turns, func(t failures.Turn) bool { return t.At.Before(at) })
		x.Repeated = x.Repeated && len(x.Turns) > 1
	}
	g.Repeats = slices.DeleteFunc(g.Repeats, func(x coach.ShownSession) bool { return len(x.Turns) == 0 })
	return g, nil
}
