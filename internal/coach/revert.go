package coach

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// revertBlock is Revert for a target that changed since the apply: it takes
// rec's fix out of cur and leaves every other byte of it. It refuses, before
// any write, unless the fix is there once and exactly as apply wrote it.
func revertBlock(o Outcome, rec Record, cur []byte, mode os.FileMode, opt Options) (Outcome, error) {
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
	o.SHA256 = hashHex(next)
	return revertTo(change{target: rec.Target, cur: cur, exists: true, next: next, mode: mode}, o, rec, opt)
}

// revertTo writes the file without rec's fix and records that.
func revertTo(c change, o Outcome, rec Record, opt Options) (Outcome, error) {
	now := opt.now()
	// Not apply's name: an apply in the same second has its backup here.
	backup, err := c.save(rec.ID, filepath.Base(c.target)+".before-revert", "", now, opt, func(backup, _ string) Record {
		if !o.BlockOnly {
			backup = rec.Backup
		}
		return Record{
			Action: ActionReverted, ID: rec.ID, Rule: rec.Rule, Target: rec.Target, RevertedAt: &now,
			Label: rec.Label, Days: rec.Days, Backup: backup, SHA256: o.SHA256, Project: rec.Project,
		}
	})
	if err != nil {
		return o, unsaved("revert", rec.ID, err)
	}
	o.Backup = backup
	return o, nil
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
// A line added right under it, which may be part of a rewording, makes it
// differ.
func findBlock(cur string, rec Record) (lines []string, start, end int, err error) {
	block := rec.block()
	b := blockOf(cur, rec.ID)
	// A block that ends the file may have lost its final newline.
	if strings.TrimSuffix(b.text, "\n") != strings.TrimSuffix(block, "\n") {
		return nil, 0, 0, fmt.Errorf("its block is not as applied:\n%s", unifiedDiff("applied", "current", []byte(block), []byte(b.text)))
	}
	return b.lines, b.start, b.end, nil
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
