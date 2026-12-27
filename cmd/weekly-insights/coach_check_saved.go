package main

import (
	"os"
	"slices"
	"sync"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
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
	if err != nil {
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
	if i < 0 || weeks[i].ByProject == nil || weeks[i].Sources == nil {
		return c, nil
	}
	// A week saved without a session that is gone, after it was deleted or
	// before it began, does not hold its numbers.
	if unseen, err := w.unseen(rec.Project, b, weeks, weeks[i]); err != nil || unseen {
		return c, err
	}
	// A saved count has no time within its week, so one that began before the
	// fix holds calls from before it.
	if _, after := coach.JudgedWindows(rec, weeks[i:i+1]); !base && len(after) == 0 {
		c.loss.Gap = coach.GapMixed
		return c, nil
	}
	snap, calls, _ := coach.SavedWindow(rec, b.snap, withRest(rec.Project, weeks[i], b))
	if !base && w.behind(rec, weeks[i], b, calls) {
		return c, nil
	}
	c.snap, c.calls = snap, calls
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

// withRest is what a saved week holds for dir, and with it the sessions of the
// window on disk that the week did not count, as they are now: one that began
// after the hour the timer saved the week at is in the window all the same.
func withRest(dir string, week snapshot.Snapshot, b builtWindow) snapshot.ProjectCounts {
	sum := projectCounts(week.ByProject, dir)
	for _, s := range b.r.Substantive {
		id := s.Meta.SessionID
		if week.Sources[id].Counted {
			continue
		}
		sum = countSession(sum, s, b.each[id].Failures, b.each[id].Read)
	}
	return sum
}

// behind says whether the files left hold more than the week saved for them,
// so that its numbers would speak against them. For failed calls, a session it
// counted ran on after the week was saved: its transcript is newer, or the
// calls on disk are more than saved gives. For a rate, a session it counted
// has facets from another source by now, or has them where it had none.
func (w *projectWindows) behind(rec coach.Record, week snapshot.Snapshot, b builtWindow, saved coach.Calls) bool {
	if !rec.CountsCalls() {
		return slices.ContainsFunc(b.r.Substantive, func(s model.Session) bool {
			had := week.Sources[s.Meta.SessionID]
			return had.Counted && had.Facets != s.FacetSource
		})
	}
	count := func(fs []failures.Failure) int {
		n, err := coach.Measure(rec, b.snap, func(snapshot.Snapshot) []failures.Failure { return fs })
		if err != nil {
			return 0
		}
		return n.Count
	}
	at, _ := time.Parse(time.RFC3339, week.GeneratedAt)
	return count(b.calls.Failures) > count(saved.Failures) ||
		slices.ContainsFunc(b.r.Substantive, func(s model.Session) bool {
			id := s.Meta.SessionID
			fi, err := os.Stat(w.p.TranscriptPath(id))
			// The week is saved to the second.
			return week.Sources[id].Counted && err == nil && fi.ModTime().Truncate(time.Second).After(at)
		})
}

// goneFrom is how many sessions of dir are gone from the window b, transcript
// and metadata. A saved week of any length whose days overlap the window is the
// witness: it saved more sessions for the paths under dir than are left of
// them. They may be of its other days, which is not known once they are gone.
// Without such a week nothing is seen.
//
// It is the least number that all the witnesses allow. Two weeks that name the
// same session saw one loss, and a week that names none may have seen what
// another one did. The sessions a week names are of any project, so no more
// than it lost for dir are taken from it.
func (w *projectWindows) goneFrom(dir string, b builtWindow, weeks []snapshot.Snapshot) (int, error) {
	gone, unnamed := 0, 0
	seen := map[string]bool{}
	for _, s := range weeks {
		if !overlaps(s, b) {
			continue
		}
		n, err := w.goneIn(dir, s)
		if err != nil {
			return 0, err
		}
		if s.Sources == nil {
			more := max(0, n-gone)
			gone, unnamed = gone+more, unnamed+more
			continue
		}
		all, err := w.onDisk()
		if err != nil {
			return 0, err
		}
		here, again := 0, 0
		for id, had := range s.Sources {
			if !had.Counted || all[id] || outside(weeks, b, id) {
				continue
			}
			here++
			if seen[id] {
				again++
			}
			seen[id] = true
		}
		gone += max(0, min(n, here)-min(gone, again+unnamed))
	}
	return gone, nil
}

// overlaps says whether days of a saved week are days of the window.
func overlaps(s snapshot.Snapshot, b builtWindow) bool {
	start, end := savedSpan(s)
	return start.Before(b.r.End) && end.After(b.r.Start)
}

// outside says whether the session is not of the window b. A saved week that
// ended before b began names it. Or the week saved for a later judged week
// names it, where the check reads it, and the week saved for b does not: the
// week the timer saved next covers the last day of b from the hour it ran the
// week before. A week that ends less than the length of b after it is saved
// for no judged week beside b.
func outside(weeks []snapshot.Snapshot, b builtWindow, id string) bool {
	of := b.snap.Window
	own, later := false, false
	for _, s := range weeks {
		if _, named := s.Sources[id]; !named {
			continue
		}
		_, end := savedSpan(s)
		switch {
		case !end.After(b.r.Start):
			return true
		case s.Window.Days != of.Days:
		case s.Window.Label == of.Label:
			own = true
		case !end.Before(b.r.End.AddDate(0, 0, of.Days-1)):
			later = true
		}
	}
	return later && !own
}

// unseen says whether a session that is gone may be of the window b without
// being in the numbers of read, the week saved for it. Another saved week whose
// days overlap the window counted such a session, for some project, and it is
// not of another judged week.
func (w *projectWindows) unseen(dir string, b builtWindow, weeks []snapshot.Snapshot, read snapshot.Snapshot) (bool, error) {
	for _, s := range weeks {
		if !overlaps(s, b) {
			continue
		}
		n, err := w.goneIn(dir, s)
		if err != nil {
			return false, err
		}
		if n == 0 {
			continue
		}
		if s.Sources == nil {
			return true, nil
		}
		all, err := w.onDisk()
		if err != nil {
			return false, err
		}
		for id, had := range s.Sources {
			if had.Counted && !read.Sources[id].Counted && !all[id] && !outside(weeks, b, id) {
				return true, nil
			}
		}
	}
	return false, nil
}

// onDisk is the IDs of the sessions on disk, of any project and any day.
func (w *projectWindows) onDisk() (map[string]bool, error) {
	if w.all == nil {
		r, err := w.sel(window.Options{Start: time.Unix(0, 0), End: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), IncludeScratch: true})
		if err != nil {
			return nil, err
		}
		w.all = map[string]bool{}
		for _, m := range r.All {
			w.all[m.SessionID] = true
		}
	}
	return w.all, nil
}

// goneIn is how many of the sessions a saved week counted for dir are gone.
func (w *projectWindows) goneIn(dir string, s snapshot.Snapshot) (int, error) {
	had := projectCounts(s.ByProject, dir).Sessions
	if s.ByProject == nil {
		for path, n := range s.Projects {
			if window.Under(path, dir) {
				had += n
			}
		}
	}
	left, err := w.left(dir, s)
	return had - left, err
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
	if w.disk[dir] == nil {
		// Of any day, and with no config, so one that it leaves out by now is
		// among them.
		r, err := w.sel(window.Options{Start: time.Unix(0, 0), End: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), Project: dir})
		if err != nil {
			return 0, err
		}
		w.disk[dir] = map[string]bool{}
		for _, m := range r.Kept {
			w.disk[dir][m.SessionID] = true
		}
	}
	n := 0
	for id, had := range s.Sources {
		if had.Counted && w.disk[dir][id] {
			n++
		}
	}
	return n, nil
}

// savedSpan is the time a saved week covers: its days back from its end, as
// its sessions were selected.
func savedSpan(s snapshot.Snapshot) (start, end time.Time) {
	end = savedWindow(s, store.Config{}).End
	return end.AddDate(0, 0, -s.Window.Days), end
}
