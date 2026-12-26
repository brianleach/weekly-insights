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
	for end := time.Now().Add(lockWait); ; time.Sleep(5 * time.Millisecond) {
		got, err := tryLock(f)
		if got {
			return f, nil
		}
		if err == nil && time.Now().After(end) {
			err = errBusy
		} else if err != nil {
			err = fmt.Errorf("locking %s: %w", path, err)
		}
		if err != nil {
			f.Close()
			return nil, err
		}
	}
}
