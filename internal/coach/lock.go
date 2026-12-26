package coach

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// lockFile is under <reportsDir>/coach. It stays there, empty: a command that
// removed it could take it away from the next one.
const lockFile = "lock"

var errBusy = errors.New("another coach command is running; nothing was written; try again when it is done")

// lockWait is how long a command waits for another one. Tests shorten it.
var lockWait = 5 * time.Second

// locked runs f as the only coach command that writes, so that no other one
// changes a file or a record between f's first read and its record. A dry run
// writes nothing, not even the lock. f must not call locked again.
func locked[T any](opt Options, f func() (T, error)) (T, error) {
	if !opt.Write {
		return f()
	}
	var none T
	held, err := lock(opt.ReportsDir)
	if err != nil {
		return none, err
	}
	// The system does this too when the command dies.
	defer held.Close()
	return f()
}

func lock(reportsDir string) (*os.File, error) {
	if reportsDir == "" {
		return nil, errors.New("reports directory is empty")
	}
	path := filepath.Join(reportsDir, "coach", lockFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := notSymlink(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := waitLock(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func waitLock(f *os.File) error {
	for end := time.Now().Add(lockWait); ; time.Sleep(5 * time.Millisecond) {
		got, err := tryLock(f)
		switch {
		case got:
			return nil
		case err != nil:
			return fmt.Errorf("locking %s: %w", f.Name(), err)
		case time.Now().After(end):
			return errBusy
		}
	}
}

// Settled runs read while no coach command writes, so that the records and the
// files it reads belong together. Where the lock fails for another reason than
// such a command, none can write, and read runs without it.
func Settled(reportsDir string, read func() error) error {
	// Without this folder there are no records, and reading makes no folder.
	if _, err := os.Stat(filepath.Join(reportsDir, "coach")); err != nil {
		return read()
	}
	held, err := lock(reportsDir)
	if errors.Is(err, errBusy) {
		return err
	}
	if err == nil {
		defer held.Close()
	}
	return read()
}
