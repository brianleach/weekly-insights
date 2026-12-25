package coach

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brianleach/weekly-insights/internal/safeio"
)

// revertBlock is Revert for a target that changed since the apply: it takes
// rec's fix out of cur and leaves every other byte of it. It refuses, before
// any write, unless the fix is there once and exactly as apply wrote it.
func revertBlock(o Outcome, rec Record, cur []byte, mode os.FileMode, opt Options) (Outcome, error) {
	if err := notSymlink(rec.Target); err != nil {
		return o, fmt.Errorf("refusing to revert %s: %w", rec.ID, err)
	}
	if rec.Change == "" || rec.AppliedAt == nil {
		return o, fmt.Errorf("refusing to revert %s: %s changed after it was applied, and its record is too old to say which lines are the fix; the edits since:\n%s",
			rec.ID, rec.Target, editsSince(rec, cur))
	}
	var next []byte
	var err error
	if _, ok := allowKey(rec.Change); ok {
		next, err = removeAllow(cur, rec.Change)
	} else {
		next, err = removeBlock(string(cur), rec)
	}
	if err != nil {
		return o, fmt.Errorf("refusing to revert %s: %s changed after it was applied: %w", rec.ID, rec.Target, err)
	}
	name := filepath.Base(rec.Target)
	o.Diff, o.BlockOnly = unifiedDiff("a/"+name, "b/"+name, cur, next), true
	if !opt.Write {
		return o, nil
	}
	now := opt.now()
	dir := filepath.Join(opt.ReportsDir, "coach", "backups", now.Format("20060102T150405Z"), rec.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return o, fmt.Errorf("creating %s: %w", dir, err)
	}
	// Not apply's name: an apply in the same second has its backup here.
	backup := filepath.Join(dir, name+".before-revert")
	if err := safeio.WriteFile(backup, cur, 0o600); err != nil {
		return o, err
	}
	o.Backup = backup
	if err := safeio.WriteFile(rec.Target, next, mode); err != nil {
		return o, err
	}
	o.SHA256 = hashHex(next)
	return o, appendRecord(opt.ReportsDir, Record{
		Action: ActionReverted, ID: rec.ID, Rule: rec.Rule, Target: rec.Target, RevertedAt: &now,
		Label: rec.Label, Days: rec.Days, Backup: backup, SHA256: o.SHA256, Project: rec.Project,
	})
}

// notSymlink refuses a recorded target that became a link since: a write
// would replace the link with a copy.
func notSymlink(target string) error {
	fi, err := os.Lstat(target)
	if err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		err = fmt.Errorf("%s is now a symlink", target)
	}
	return err
}

// editsSince is the diff from the file as apply left it to cur.
func editsSince(rec Record, cur []byte) string {
	applied, _ := os.ReadFile(rec.AppliedCopy)
	return unifiedDiff("applied", "current", applied, cur)
}

// findBlock is cur as lines, and where rec's block starts and ends in them.
// The block runs from its comment to the next blank line, so a line added
// right under it, which may be part of a rewording, makes it differ.
func findBlock(cur string, rec Record) (lines []string, start, end int, err error) {
	block := rec.block()
	lines = splitLines(cur)
	var found strings.Builder
	for i := 0; i < len(lines); i++ {
		if !strings.Contains(lines[i], managedMarker(rec.ID)) {
			continue
		}
		start = i
		for ; i < len(lines) && !isBlank(lines[i]); i++ {
			found.WriteString(lines[i])
		}
		end = i
	}
	// A block that ends the file may have lost its final newline.
	if strings.TrimSuffix(found.String(), "\n") != strings.TrimSuffix(block, "\n") {
		return nil, 0, 0, fmt.Errorf("its block is not as applied:\n%s", unifiedDiff("applied", "current", []byte(block), []byte(found.String())))
	}
	return lines, start, end, nil
}

// removeBlock takes rec's block out of cur, with the blank line above it and
// the managed heading when nothing else is under that.
func removeBlock(cur string, rec Record) ([]byte, error) {
	lines, start, end, err := findBlock(cur, rec)
	if err != nil {
		return nil, err
	}
	head, tail := dropBlankAbove(lines[:start]), lines[end:]
	h := len(head) - 1
	for h >= 0 && isBlank(head[h]) {
		h--
	}
	if h >= 0 && strings.TrimRight(head[h], "\r\n") == ManagedHeading {
		next := slices.IndexFunc(tail, func(l string) bool { return !isBlank(l) })
		if next < 0 || endsManagedSection(tail[next]) {
			head = slices.Concat(dropBlankAbove(head[:h]), head[h+1:])
		}
	}
	return []byte(strings.Join(head, "") + strings.Join(tail, "")), nil
}

func isBlank(line string) bool { return strings.TrimSpace(line) == "" }

// dropBlankAbove is lines without a last empty one, the kind apply adds.
func dropBlankAbove(lines []string) []string {
	if n := len(lines); n > 0 && lines[n-1] == "\n" {
		return lines[:n-1]
	}
	return lines
}

// removeAllow cuts the one entry equal to rule out of permissions.allow. It
// edits the source text, so nothing else is reformatted. Every permissions
// and allow key counts, because a repeated key could keep the rule in force.
func removeAllow(cur []byte, rule string) ([]byte, error) {
	root, err := parseSettings(cur)
	if err != nil {
		return nil, err
	}
	var at []*jnode
	for _, perms := range root.fields("permissions") {
		for _, allow := range perms.fields("allow") {
			if allow.kind != '[' {
				return nil, errors.New("permissions.allow is not an array")
			}
			for _, v := range allow.vals {
				if v.isString(rule) {
					at = append(at, v)
				}
			}
		}
	}
	if len(at) != 1 {
		return nil, fmt.Errorf("permissions.allow lists %s %d times, not once", rule, len(at))
	}
	const space = " \t\r\n"
	end := at[0].end
	before := string(cur[:end-len(at[0].raw)])
	after := string(cur[end:])
	if rest, ok := strings.CutPrefix(strings.TrimLeft(after, space), ","); ok {
		return []byte(before + strings.TrimLeft(rest, space)), nil
	}
	trimmed := strings.TrimRight(before, space)
	if rest, ok := strings.CutSuffix(trimmed, ","); ok {
		return []byte(rest + after), nil
	}
	return []byte(trimmed + strings.TrimLeft(after, space)), nil
}
