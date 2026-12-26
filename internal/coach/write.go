package coach

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/brianleach/weekly-insights/internal/safeio"
)

// change is a new version of a file that a person may be editing.
type change struct {
	target string
	// cur is the file as it was read first, and exists whether it was there.
	cur    []byte
	exists bool
	next   []byte
	// remove takes the file away instead of writing next.
	remove bool
	mode   os.FileMode
}

var (
	errChanged    = errors.New("changed while this ran")
	errUnrecorded = errors.New("the change could not be recorded")
)

// beforeWrite and afterLook are replaced in tests that edit the file at the
// last moment, before and after it is looked at again.
var (
	beforeWrite = func() {}
	afterLook   = func() {}
)

// unchanged refuses a target that is no longer the file that was read first.
func (c change) unchanged() error {
	if err := notSymlink(c.target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	b, mode, exists, err := readTarget(c.target)
	if err != nil {
		return err
	}
	if exists != c.exists || exists && mode != c.mode || !bytes.Equal(b, c.cur) {
		return fmt.Errorf("%s %w", c.target, errChanged)
	}
	return nil
}

// write replaces or removes the target unless it changed. A second name keeps
// the old file for one more look afterwards, since an editor may have saved
// into it right after the last one. Without hard links there is no such look.
func (c change) write() error {
	old := filepath.Join(filepath.Dir(c.target), fmt.Sprintf(".%s.old%d", filepath.Base(c.target), os.Getpid()))
	linked := false
	ask := func() error {
		beforeWrite()
		linked = c.exists && os.Link(c.target, old) == nil
		if err := c.unchanged(); err != nil {
			return err
		}
		afterLook()
		return nil
	}
	var err error
	if !c.remove {
		err = safeio.WriteFileIf(c.target, c.next, c.mode, ask)
	} else if err = ask(); err == nil {
		err = os.Remove(c.target)
	}
	if !linked {
		return err
	}
	if err != nil {
		os.Remove(old)
		return err
	}
	return c.lookOnce(old)
}

// lookOnce puts the old file back when it was edited after the last look.
func (c change) lookOnce(old string) error {
	was := c
	was.target = old
	// A target that is no longer what was written holds a newer edit.
	if was.unchanged() == nil || c.undone().unchanged() != nil {
		os.Remove(old)
		return nil
	}
	if err := os.Rename(old, c.target); err != nil {
		return fmt.Errorf("%s %w, and the edit is in %s: %w", c.target, errChanged, old, err)
	}
	return fmt.Errorf("%s %w", c.target, errChanged)
}

// undone is the change that puts the file back as it was.
func (c change) undone() change {
	return change{target: c.target, cur: c.next, exists: !c.remove, next: c.cur, remove: !c.exists, mode: c.mode}
}

// save writes the change and appends the record that record makes of the copies'
// paths, or does neither. The copies are the file as it was, named before, and
// with an after also the file as it is then.
func (c change) save(id, before, after string, now time.Time, opt Options, record func(backup, applied string) Record) (backup string, err error) {
	dir := filepath.Join(opt.ReportsDir, "coach", "backups", now.Format("20060102T150405Z"), id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	var made []string
	// Remove spares a directory in use.
	drop := func() {
		for _, p := range made {
			os.Remove(p)
		}
		for d, n := dir, 0; n < 4 && os.Remove(d) == nil; n++ {
			d = filepath.Dir(d)
		}
	}
	keep := func(name string, b []byte) (string, error) {
		f, err := newFile(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		made = append(made, f.Name())
		_, err = f.Write(b)
		return f.Name(), errors.Join(err, f.Close())
	}
	if c.exists {
		if backup, err = keep(before, c.cur); err != nil {
			drop()
			return "", err
		}
	}
	applied := ""
	if after != "" {
		if applied, err = keep(after, c.next); err != nil {
			drop()
			return "", err
		}
	}
	if err := c.write(); err != nil {
		drop()
		return "", runAgain(err)
	}
	err = appendRecord(opt.ReportsDir, appliedFile, record(backup, applied))
	if err == nil {
		return backup, nil
	}
	err = fmt.Errorf("%w: %w", errUnrecorded, err)
	undo := c.undone().write()
	switch {
	case undo == nil:
		drop()
		return "", fmt.Errorf("%w; %s was put back as it was", err, c.target)
	case c.exists:
		return backup, fmt.Errorf("%w; %s was not put back: %w; a copy from before the change is %s", err, c.target, undo, backup)
	}
	return "", fmt.Errorf("%w; %s was not removed again: %w; it was not there before the change", err, c.target, undo)
}

// unsaved is the error of a save that verb asked for.
func unsaved(verb, id string, err error) error {
	if errors.Is(err, errUnrecorded) {
		return fmt.Errorf("%s: %w", id, err)
	}
	return fmt.Errorf("refusing to %s %s: %w", verb, id, err)
}

func runAgain(err error) error {
	if errors.Is(err, errChanged) {
		return fmt.Errorf("%w; run it again", err)
	}
	return err
}

// newFile creates path, numbered when another change in the same second has it.
func newFile(path string) (*os.File, error) {
	for p, n := path, 2; ; n++ {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
		p = fmt.Sprintf("%s-%d", path, n)
	}
}
