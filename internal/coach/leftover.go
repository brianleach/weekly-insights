package coach

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// leftover is what follows the file's own name in the names write uses beside
// it, for the second name and for safeio's temporary file, with the process.
var leftover = regexp.MustCompile(`^\.(old|tmp)([1-9][0-9]*)(-[0-9]+)?$`)

// dropLeftovers removes what a killed command left beside target. A second name
// may hold an edit that is nowhere else, and stays then. It needs the lock.
func dropLeftovers(target, reportsDir string) {
	dir, prefix := filepath.Dir(target), "."+filepath.Base(target)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		rest, ours := strings.CutPrefix(e.Name(), prefix)
		m := leftover.FindStringSubmatch(rest)
		if !ours || m == nil || (m[1] == "tmp") != (m[3] != "") || !e.Type().IsRegular() {
			continue
		}
		pid, err := strconv.Atoi(m[2])
		if err != nil || !gone(pid) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if m[1] == "tmp" || isKept(path, target, reportsDir) {
			os.Remove(path)
		}
	}
}

// isKept says whether target or a backup holds the same as path.
func isKept(path, target, reportsDir string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	same := func(other string) bool {
		o, err := os.ReadFile(other)
		return err == nil && bytes.Equal(o, b)
	}
	found := same(target)
	filepath.WalkDir(filepath.Join(reportsDir, "coach", "backups"), func(p string, d fs.DirEntry, err error) error {
		if found {
			return fs.SkipAll
		}
		found = err == nil && d.Type().IsRegular() && same(p)
		return nil
	})
	return found
}
