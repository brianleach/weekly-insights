package main

import (
	"slices"
	"sync"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// savedFunc lists the saved weeks.
type savedFunc func() ([]snapshot.Snapshot, error)

// listSaved is replaced in tests that count how often the saved weeks are read.
var listSaved = snapshot.List

// savedOnce reads the saved weeks once, at the first call.
func savedOnce(p store.Paths) savedFunc {
	return sync.OnceValues(func() ([]snapshot.Snapshot, error) { return listSaved(p) })
}

// countedWindow is a window of a project as coach check counts it: from the
// sessions on disk, or with the numbers of the saved week where some of them
// are gone.
type countedWindow struct {
	snap  snapshot.Snapshot
	calls coach.Calls
	loss  coach.Loss
	// disk is the window as the sessions on disk give it.
	disk builtWindow
}

// counted is the window of rec's project that ends at end. base is the week the
// fix was proposed from, whose count is on the record: only its sessions and
// where their facets were from are read.
//
// A window is counted from disk, and no saved number is read, unless something
// of it is gone: a session, which only a saved week can show, or for a rule
// that counts failed calls a transcript.
func (w *projectWindows) counted(rec coach.Record, end time.Time, base bool) (countedWindow, error) {
	b, err := w.window(rec, end)
	c := countedWindow{snap: b.snap, calls: b.calls, disk: b}
	if err != nil || w.saved == nil {
		return c, err
	}
	weeks, err := w.saved()
	if err != nil {
		return c, err
	}
	gone, err := w.goneFrom(rec.Project, b, weeks)
	if err != nil {
		return c, err
	}
	unread := !base && rec.CountsCalls() && b.calls.Read < b.calls.Sessions
	if gone == 0 && !unread {
		return c, nil
	}
	c.loss = coach.Loss{Gone: gone, Gap: coach.GapNotSaved}
	if _, _, kept := coach.SavedWindow(rec, b.snap, snapshot.ProjectCounts{}); !kept && !base {
		c.loss.Gap = coach.GapNotKept
		return c, nil
	}
	i := slices.IndexFunc(weeks, func(s snapshot.Snapshot) bool {
		return s.Window.Label == b.snap.Window.Label && s.Window.Days == b.snap.Window.Days
	})
	if i < 0 || weeks[i].ByProject == nil {
		return c, nil
	}
	// A saved count has no time within its week, so one that began before the
	// fix holds calls from before it.
	if _, after := coach.JudgedWindows(rec, weeks[i:i+1]); !base && len(after) == 0 {
		c.loss.Gap = coach.GapMixed
		return c, nil
	}
	c.snap, c.calls, _ = coach.SavedWindow(rec, b.snap, projectCounts(weeks[i].ByProject, rec.Project))
	c.loss = coach.Loss{Saved: true}
	if !base && rec.CountsCalls() && c.calls.Read < c.calls.Sessions {
		c.loss = coach.Loss{Gap: coach.GapNotKnown}
	}
	return c, nil
}

// projectCounts adds up what a saved week holds for the paths at or under dir.
func projectCounts(week map[string]snapshot.ProjectCounts, dir string) snapshot.ProjectCounts {
	sum := snapshot.ProjectCounts{Known: map[string]int{}, FacetSource: map[string]int{}, Friction: map[string]int{}}
	add := func(to, from map[string]int) {
		for k, n := range from {
			to[k] += n
		}
	}
	for path, c := range week {
		if !window.Under(path, dir) {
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

// goneFrom is how many sessions of dir are gone from the window b, transcript
// and metadata. A saved week of any length whose days overlap the window is the
// witness: it saved more sessions for the paths under dir than are left of
// them. They may be of its other days, which is not known once they are gone.
// Without such a week nothing is seen.
func (w *projectWindows) goneFrom(dir string, b builtWindow, weeks []snapshot.Snapshot) (int, error) {
	k := windowKey(b.snap.Window.Label, b.snap.Window.Days)
	if n, ok := w.gone[k]; ok {
		return n, nil
	}
	gone := 0
	for _, s := range weeks {
		if start, end := savedSpan(s); !start.Before(b.r.End) || !end.After(b.r.Start) {
			continue
		}
		had := projectCounts(s.ByProject, dir).Sessions
		if s.ByProject == nil {
			for path, n := range s.Projects {
				if window.Under(path, dir) {
					had += n
				}
			}
		}
		left, err := w.left(dir, s)
		if err != nil {
			return 0, err
		}
		gone = max(gone, had-left)
	}
	w.gone[k] = gone
	return gone, nil
}

// left is how many of the sessions a saved week counted for dir are still on
// disk. One that the config leaves out by now is. A week without sources does
// not name its sessions, so those of its days are selected again, and one that
// is too short by now is not found.
func (w *projectWindows) left(dir string, s snapshot.Snapshot) (int, error) {
	if s.Sources == nil {
		var failed error
		o := beforeSave(s, w.cfg, func(o window.Options) window.Result {
			r, err := w.sel(o)
			failed = err
			return r
		})
		if failed != nil {
			return 0, failed
		}
		o.IncludeScratch, o.Project = true, dir
		r, err := w.sel(o)
		return len(r.Substantive), err
	}
	if w.disk == nil {
		r, err := w.sel(window.Options{Start: time.Unix(0, 0), End: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), IncludeScratch: true, Project: dir})
		if err != nil {
			return 0, err
		}
		w.disk = map[string]bool{}
		for _, m := range r.Kept {
			w.disk[m.SessionID] = true
		}
	}
	n := 0
	for id, had := range s.Sources {
		if had.Counted && w.disk[id] {
			n++
		}
	}
	return n, nil
}

// savedSpan is the time a saved week covers.
func savedSpan(s snapshot.Snapshot) (start, end time.Time) {
	end = savedWindow(s, store.Config{}).End
	if start, err := time.Parse(time.RFC3339, s.Window.Start); err == nil {
		return start, end
	}
	days := s.Window.Days
	if days <= 0 {
		days = window.DefaultDays
	}
	return end.AddDate(0, 0, -days), end
}
