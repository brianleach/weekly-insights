package main

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// replaceUsage is the help of --replace in the commands that save a week.
const replaceUsage = "save the week also when that loses something of the one saved before, which is copied first"

// countWeek counts the window from disk and notes what each session was counted
// from. It returns the failed calls too.
func countWeek(p store.Paths, disk window.Loaded, o window.Options, collapses map[string]map[string]bool) (snapshot.Snapshot, []failures.Failure) {
	r := disk.Select(o)
	snap := snapshot.Build(r, o.Days, collapses)
	snap.Sources = map[string]snapshot.Source{}
	for _, m := range r.All {
		snap.Sources[m.SessionID] = snapshot.Source{Metadata: !disk.IsDerived(m.SessionID)}
	}
	snap.ByProject = map[string]snapshot.ProjectCounts{}
	var fails []failures.Failure
	for _, s := range r.Substantive {
		found, read := failures.CollectCounted(p, []model.Session{s})
		fails = append(fails, found...)
		id := s.Meta.SessionID
		src := snap.Sources[id]
		src.Counted, src.Transcript, src.Facets = true, read > 0, s.FacetSource
		snap.Sources[id] = src
		path := cmp.Or(s.Meta.ProjectPath, "?") // as in Projects
		snap.ByProject[path] = countSession(snap.ByProject[path], s, found, read)
	}
	// Failures are counted from the transcripts, which Build does not read, so
	// the block is attached here. It is additive: a snapshot without it is
	// still a valid snapshot.
	snap.Failures = failures.SnapshotSummary(failures.Summarize(fails, len(r.Substantive)))
	return snap, fails
}

// saveWeek saves snap, which was counted from disk. A week saved before it
// stays when something it was counted from is gone. With replace it is copied
// and then replaced. So is one of a version that did not note its sources,
// since not every loss of it can be seen.
func saveWeek(p store.Paths, cfg store.Config, disk window.Loaded, snap snapshot.Snapshot, replace bool) (string, error) {
	noted := false
	if !replace {
		var err error
		if noted, err = keepSaved(p, cfg, disk, snap.Window.Label, snap.Window.Days); err != nil {
			return "", err
		}
	}
	if !noted {
		copied, err := copySaved(p, snap.Window.Label, snap.Window.Days)
		if err != nil {
			return "", fmt.Errorf("the saved week was kept, since it could not be copied: %w", err)
		}
		if copied != "" && !replace {
			fmt.Fprintln(os.Stderr, "the week saved before is from an older version, which did not note what it was counted from: something of it may be gone without being seen")
		}
		if copied != "" {
			fmt.Fprintf(os.Stderr, "the week saved before is kept as %s\n", copied)
		}
	}
	path, err := snapshot.Save(p, snap)
	if err == nil {
		dropCutOff(p.Snapshots(), time.Now())
	}
	return path, err
}

// cutOff is the temporary name of a copy that copySaved makes.
var cutOff = regexp.MustCompile(`^\.\d{4}-\d{2}-\d{2}(-\d+d)?\.json\.copy-\d+$`)

// dropCutOff removes the copies that a kill left unfinished. One of the last
// day may be of a run that is still going. What cannot be removed is tried
// again at the next save.
func dropCutOff(dir string, now time.Time) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && cutOff.MatchString(e.Name()) && now.Sub(fi.ModTime()) > 24*time.Hour {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// keepSaved is an error when the week saved for these days must not be replaced.
// It also says whether that week notes what it was counted from, so that nothing
// else can be lost.
func keepSaved(p store.Paths, cfg store.Config, disk window.Loaded, label string, days int) (noted bool, err error) {
	saved, err := snapshot.LoadWindow(p, label, days)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	why := ""
	if err != nil {
		why = "what it holds is not known, " + err.Error()
	} else if why = lostSince(p, cfg, disk, saved); why == "" {
		return saved.Sources != nil, nil
	}
	return false, fmt.Errorf("the saved week %s was kept and nothing was written: %s; to save it anyway add --replace once, which copies the old file first and clears this",
		strings.TrimSuffix(snapshot.FileName(label, days), ".json"), why)
}

// copySaved copies the file of a saved week beside it, under a name that no
// reader of saved weeks matches and no earlier copy has. It returns the path,
// or "" when no week is saved. The copy gets that name only once all of it is
// on disk, so a file with that name is never cut off.
func copySaved(p store.Paths, label string, days int) (string, error) {
	path := filepath.Join(p.Snapshots(), snapshot.FileName(label, days))
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(p.Snapshots(), "."+filepath.Base(path)+".copy-") // 0600
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // still there only when the copy failed
	_, err = tmp.Write(b)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", err
	}
	name := path + ".before-replace"
	for n := 2; ; n++ {
		if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return "", err
		}
		name = fmt.Sprintf("%s.before-replace-%d", path, n)
	}
	if err := os.Rename(tmp.Name(), name); err != nil {
		return "", err
	}
	// The old week goes next, so the new name has to be on disk before that.
	dir, err := os.Open(p.Snapshots())
	if err != nil {
		return "", err
	}
	defer dir.Close()
	return name, dir.Sync()
}

// beforeSave selects the sessions of a saved week's window that had started
// when it was saved. One that started later would make up for one that is gone.
// sel selects a window from the sessions on disk.
func beforeSave(saved snapshot.Snapshot, cfg store.Config, sel func(window.Options) window.Result) window.Options {
	o := savedWindow(saved, cfg)
	// A time before the window is from a clock that was wrong.
	start := sel(o).Start
	if at, err := time.Parse(time.RFC3339, saved.GeneratedAt); err == nil && at.After(start) && at.Before(o.End) {
		o.Start, o.End = start, at
	}
	return o
}

// lostSince is what a saved week was counted from and is gone from disk now, or
// "" when nothing is. A session that is still there and would not count any more
// is not gone.
func lostSince(p store.Paths, cfg store.Config, disk window.Loaded, saved snapshot.Snapshot) string {
	if saved.Sources == nil {
		return seenLost(p, cfg, disk, saved)
	}
	now := map[string]bool{}
	for _, m := range disk.Sessions() {
		now[m.SessionID] = true
	}
	gone, metadata, facets, transcripts := 0, 0, 0, 0
	failed := saved.Failures != nil && saved.Failures.Total > 0
	for id, had := range saved.Sources {
		if !now[id] {
			gone++
			continue
		}
		if !had.Counted {
			continue
		}
		if had.Metadata && disk.IsDerived(id) {
			metadata++
		}
		// Those of /insights are replaced by extract. The other way round is a loss.
		if _, src := p.LoadFacets(id); src != had.Facets && (src == "" || had.Facets == store.SourceCanonical) {
			facets++
		}
		if had.Transcript && (failed || saved.ByProject != nil) {
			if _, read := failures.CollectCounted(p, []model.Session{{Meta: model.SessionMeta{SessionID: id}}}); read == 0 {
				transcripts++
			}
		}
	}
	switch {
	case gone > 0:
		return sessionsGone(gone, saved)
	case metadata > 0:
		return fmt.Sprintf("the metadata from /insights of %d of its sessions is gone, and messages, tool calls, tokens or changed lines saved for it came from there", metadata)
	case facets > 0:
		return facetsGone(facets)
	case transcripts > 0 && failed:
		return transcriptsGone(transcripts)
	case transcripts > 0:
		return fmt.Sprintf("%d of its transcripts are gone, and what is saved from them for its projects would be lost", transcripts)
	}
	return ""
}

func sessionsGone(n int, saved snapshot.Snapshot) string {
	return fmt.Sprintf("%d of the %d sessions saved for it are gone, transcript and metadata", n, saved.Sessions.InWindow)
}

func facetsGone(n int) string {
	return fmt.Sprintf("the facets of %d of its sessions are gone, and what is saved from them would be lost", n)
}

func transcriptsGone(n int) string {
	return fmt.Sprintf("%d of its transcripts are gone, and failed calls saved for it may be in them", n)
}

// seenLost is lostSince for a week that does not note its sources. What it
// does not see: metadata gone for some sessions only, and a loss that a session
// found late makes up for.
func seenLost(p store.Paths, cfg store.Config, disk window.Loaded, saved snapshot.Snapshot) string {
	o := beforeSave(saved, cfg, disk.Select)
	o.IncludeScratch = true
	was := disk.Select(o)
	if gone := saved.Sessions.InWindow - len(was.All); gone > 0 {
		return sessionsGone(gone, saved)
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
	with := 0
	for _, m := range was.All {
		if f, _ := p.LoadFacets(m.SessionID); f != nil {
			with++
		}
	}
	if lost = max(lost, saved.Sessions.WithFacets-with); lost > 0 {
		return facetsGone(lost)
	}

	if saved.Failures != nil && saved.Failures.Total > 0 {
		// Not by the config, which may leave out others now than it did then.
		var counted []model.Session
		for _, s := range was.Substantive {
			if saved.Projects[cmp.Or(s.Meta.ProjectPath, "?")] > 0 {
				counted = append(counted, s)
			}
		}
		if _, read := failures.CollectCounted(p, counted); read < len(counted) {
			return transcriptsGone(len(counted)-read) + " (the week is from an older version, which did not note whether they were there when it was saved)"
		}
	}
	// With some metadata left it is not known whether the others ever had any.
	if was.Derived > 0 && was.Derived == len(was.All) && metadataCounts(saved) {
		return "none of its sessions has metadata from /insights any more, and tool calls, tokens or changed lines saved for it came from there"
	}
	return ""
}

// metadataCounts says whether a saved week holds counts that only the metadata
// of /insights gives. A transcript gives messages, hours and days too.
func metadataCounts(saved snapshot.Snapshot) bool {
	v := saved.Volume
	v.Messages, v.Hours, v.DaysActive = 0, 0, 0
	return v != snapshot.Volume{} || len(saved.Tools) > 0
}
