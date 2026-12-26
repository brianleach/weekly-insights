package main

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

// saveWeek saves snap, which was counted from disk. A week saved before it
// stays when something it was counted from is gone. With replace it is copied
// and then replaced.
func saveWeek(p store.Paths, cfg store.Config, disk window.Loaded, snap snapshot.Snapshot, replace bool) (string, error) {
	if !replace {
		if err := keepSaved(p, cfg, disk, snap.Window.Label, snap.Window.Days); err != nil {
			return "", err
		}
		return snapshot.Save(p, snap)
	}
	copied, err := copySaved(p, snap.Window.Label, snap.Window.Days)
	if err != nil {
		return "", fmt.Errorf("the saved week was kept, since it could not be copied: %w", err)
	}
	if copied != "" {
		fmt.Fprintf(os.Stderr, "the week saved before is kept as %s\n", copied)
	}
	return snapshot.Save(p, snap)
}

// keepSaved is an error when the week saved for these days must not be replaced.
func keepSaved(p store.Paths, cfg store.Config, disk window.Loaded, label string, days int) error {
	saved, err := snapshot.LoadWindow(p, label, days)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	why := ""
	if err != nil {
		why = "what it holds is not known, " + err.Error()
	} else if why = lostSince(p, cfg, disk, saved); why == "" {
		return nil
	}
	return fmt.Errorf("the saved week %s was kept and nothing was written: %s; to save it anyway add --replace, which copies the old file first",
		strings.TrimSuffix(snapshot.FileName(label, days), ".json"), why)
}

// copySaved copies the file of a saved week beside it, under a name that no
// reader of saved weeks matches and no earlier copy has. It returns the path,
// or "" when no week is saved.
func copySaved(p store.Paths, label string, days int) (string, error) {
	path := filepath.Join(p.Snapshots(), snapshot.FileName(label, days))
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	name := path + ".before-replace"
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	for n := 2; errors.Is(err, fs.ErrExist); n++ {
		name = fmt.Sprintf("%s.before-replace-%d", path, n)
		f, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}
	if err != nil {
		return "", err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// beforeSave selects the sessions of a saved week's window that had started
// when it was saved. One that started later would make up for one that is gone.
func beforeSave(saved snapshot.Snapshot, cfg store.Config, disk window.Loaded) window.Options {
	o := savedWindow(saved, cfg)
	// A time before the window is from a clock that was wrong.
	start := disk.Select(o).Start
	if at, err := time.Parse(time.RFC3339, saved.GeneratedAt); err == nil && at.After(start) && at.Before(o.End) {
		o.Start, o.End = start, at
	}
	return o
}

// lostSince is what a saved week was counted from and is gone from disk now, or
// "" when nothing is seen to be. It compares no totals, since a session that
// went on after the save would make up for one that is lost.
func lostSince(p store.Paths, cfg store.Config, disk window.Loaded, saved snapshot.Snapshot) string {
	o := beforeSave(saved, cfg, disk)
	o.IncludeScratch = true
	was := disk.Select(o)
	if gone := saved.Sessions.InWindow - len(was.All); gone > 0 {
		return fmt.Sprintf("%d of the %d sessions saved for it are gone, transcript and metadata", gone, saved.Sessions.InWindow)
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

	if saved.Failures != nil && saved.Failures.Total > 0 {
		// Not by the config, which may leave out others now than it did then.
		var counted []model.Session
		for _, s := range was.Substantive {
			if saved.Projects[cmp.Or(s.Meta.ProjectPath, "?")] > 0 {
				counted = append(counted, s)
			}
		}
		if _, read := failures.CollectCounted(p, counted); read < len(counted) {
			return fmt.Sprintf("%d of its transcripts are gone, and failed calls saved for it may be in them", len(counted)-read)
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
