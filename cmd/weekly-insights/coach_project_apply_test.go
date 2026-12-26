package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

// projectFixID runs coach --project and returns its R3 proposal, the fix the
// tests below apply.
func (h *projectHome) projectFixID() string {
	h.t.Helper()
	ps := byRule(h.coach("--project", h.project), coach.RuleHarness)
	if len(ps) != 1 {
		h.t.Fatalf("project proposals %+v", ps)
	}
	return ps[0].ID
}

func (h *projectHome) apply(verb string, args ...string) (string, error) {
	h.t.Helper()
	var out bytes.Buffer
	err := cmdCoachApply(&out, verb, append(args, "--claude-dir", h.claude))
	return out.String(), err
}

// TestCoachApplyProjectEndToEnd is the CLI path: the dry run shows the diff
// for DIR/CLAUDE.md and writes nothing, --write backs up, writes and records,
// and coach revert --project restores the backup.
func TestCoachApplyProjectEndToEnd(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	md := filepath.Join(h.project, "CLAUDE.md")
	writeFile(t, md, "# Demo app\n\n- Use the make targets.\n")
	// The temp dir may sit behind a symlink (macOS /var), so the target
	// printed and recorded is the resolved path.
	realMD := resolved(t, md)
	id := h.projectFixID()
	before := lstree(t, h.home)
	out, err := h.apply("apply", id, "--project", h.project)
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	for _, want := range []string{id + "  " + realMD + "\n", "+++ b/CLAUDE.md", "+" + coach.ManagedHeading,
		"dry run: nothing was written; add --write to apply"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "# Mine") {
		t.Errorf("the diff shows the global CLAUDE.md:\n%s", out)
	}
	if lstree(t, h.home) != before {
		t.Fatal("a dry run changed the home")
	}

	out, err = h.apply("apply", id, "--project", h.project, "--write")
	if err != nil || !strings.Contains(out, "backup: ") || !strings.Contains(out, "written, sha256 ") {
		t.Fatalf("write: %v\n%s", err, out)
	}
	if got := readFile(t, md); strings.Count(got, coach.ManagedHeading) != 1 {
		t.Errorf("CLAUDE.md:\n%s", got)
	}
	if readFile(t, filepath.Join(h.claude, "CLAUDE.md")) != "# Mine\n" {
		t.Errorf("the global CLAUDE.md changed")
	}
	reports := filepath.Join(h.home, "claude-weekly-insights")
	recs, err := coach.ProjectRecords(reports, h.project)
	if err != nil || len(recs) != 1 || recs[0].Target != realMD || recs[0].Project != h.project ||
		recs[0].Label != "2026-01-10" || recs[0].Days != 7 {
		t.Fatalf("records %+v, %v", recs, err)
	}
	if g, _ := coach.Records(reports); len(g) != 0 {
		t.Errorf("a global reader sees the project fix: %+v", g)
	}

	if out, err := h.apply("revert", id); err == nil ||
		err.Error() != id+" is a fix for project "+h.project+"; run coach revert --project "+h.project+" "+id {
		t.Errorf("global revert: %v\n%s", err, out)
	}
	out, err = h.apply("revert", id, "--project", h.project)
	if err != nil || !strings.Contains(out, "-"+coach.ManagedHeading) || !strings.Contains(out, "dry run") {
		t.Fatalf("revert dry run: %v\n%s", err, out)
	}
	if _, err = h.apply("revert", id, "--project", h.project, "--write"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, md); got != readFile(t, recs[0].Backup) || got != "# Demo app\n\n- Use the make targets.\n" {
		t.Errorf("not restored:\n%s", got)
	}
}

// lstree is every path under dir with its mode, a link's target and a
// file's sha256, without following links.
func lstree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %v", path, fi.Mode())
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			l, _ := os.Readlink(path)
			fmt.Fprintf(&b, " -> %s", l)
		case fi.Mode().IsRegular():
			c, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, " %x", sha256.Sum256(c))
		}
		b.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// resolved is path with every symlink in it followed.
func resolved(t *testing.T, path string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestCoachProjectKeyFollowsTheSpelling proposes and applies through a DIR
// that is a symlink: the same spelling finds the proposals, since both steps
// key on DIR as given, and the resolved spelling is told to run coach for it.
func TestCoachProjectKeyFollowsTheSpelling(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	realDir := filepath.Join(h.home, "src", "demo-app")
	if err := os.MkdirAll(filepath.Dir(realDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(h.project, realDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, h.project); err != nil {
		t.Fatal(err)
	}
	id := h.projectFixID()
	out, err := h.apply("apply", id, "--project", h.project)
	if err != nil || !strings.Contains(out, id+"  "+filepath.Join(resolved(t, realDir), "CLAUDE.md")+"\n") {
		t.Fatalf("apply through the link: %v\n%s", err, out)
	}
	reports := filepath.Join(h.home, "claude-weekly-insights")
	if _, err := h.apply("apply", id, "--project", realDir); err == nil ||
		!strings.Contains(err.Error(), "no proposals for "+realDir+" in "+filepath.Join(reports, "coach", "projects", coach.ProjectKey(realDir))) {
		t.Errorf("the resolved spelling: %v", err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCoachApplyProjectRefusals(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	reports := filepath.Join(h.home, "claude-weekly-insights")
	dir := filepath.Join(reports, "coach", "projects", coach.ProjectKey(h.project))
	before := lstree(t, h.home)
	if _, err := h.apply("apply", "abcdef012345", "--project", h.project); err == nil ||
		err.Error() != "no proposals for "+h.project+" in "+dir+"; run weekly-insights coach --project "+h.project+" first" {
		t.Errorf("no proposals: %v", err)
	}
	if _, err := h.apply("apply", "abcdef012345", "--project", h.claude); err == nil ||
		!strings.Contains(err.Error(), "is the Claude config directory") {
		t.Errorf("claude dir: %v", err)
	}
	if _, err := h.apply("revert", "abcdef012345", "--project", "/"); err == nil ||
		!strings.Contains(err.Error(), "is the filesystem root") {
		t.Errorf("root: %v", err)
	}
	if lstree(t, h.home) != before {
		t.Fatal("a refusal changed the home")
	}

	global := byRule(h.coach(), coach.RuleHarness)[0].ID
	id := h.projectFixID()
	before = lstree(t, h.home)
	if out, err := h.apply("apply", global, "--project", h.project, "--write"); err == nil ||
		!strings.Contains(err.Error(), "unknown proposal ID") || out != "" {
		t.Errorf("global ID from the project file: %v\n%s", err, out)
	}
	globalFile := filepath.Join(reports, "coach", "proposals-7d-2026-01-10.json")
	if _, err := h.apply("apply", global, "--project", h.project, "--proposals", globalFile, "--write"); err == nil ||
		!strings.Contains(err.Error(), "holds proposals for no project") {
		t.Errorf("global file named: %v", err)
	}
	if lstree(t, h.home) != before {
		t.Fatal("a refused apply changed the home")
	}
	// A symlink to the Claude config directory passes the cleaned-path check
	// but is refused once resolved, before any diff.
	link := filepath.Join(h.home, "work", "link")
	if err := os.Symlink(h.claude, link); err != nil {
		t.Fatal(err)
	}
	before = lstree(t, h.home)
	proj := filepath.Join(reports, "coach", "projects", coach.ProjectKey(h.project), "proposals-7d-2026-01-10.json")
	if _, err := h.apply("apply", id, "--project", link, "--proposals", proj); err == nil ||
		!strings.Contains(err.Error(), "holds proposals for "+h.project+", not "+link) {
		t.Errorf("link with the real project's file: %v", err)
	}
	if lstree(t, h.home) != before {
		t.Fatal("a refusal changed the home")
	}
}

// TestCoachApplyProjectSymlinkToClaudeDir is review finding 1: --project
// names a symlink to the Claude config directory and its own proposals, and
// apply refuses before any diff with nothing written.
func TestCoachApplyProjectSymlinkToClaudeDir(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	id := h.projectFixID()
	if err := os.RemoveAll(h.project); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.claude, h.project); err != nil {
		t.Fatal(err)
	}
	before := lstree(t, h.home)
	for _, write := range []bool{false, true} {
		args := []string{id, "--project", h.project}
		if write {
			args = append(args, "--write")
		}
		out, err := h.apply("apply", args...)
		if err == nil || !strings.Contains(err.Error(), "resolves to the Claude config directory") ||
			strings.Contains(out, "+++") {
			t.Errorf("write=%v: %v\n%s", write, err, out)
		}
	}
	h.dropLock()
	if lstree(t, h.home) != before {
		t.Fatal("the home changed")
	}
}

// TestGlobalOutputUnchangedByProjectRecords applies and keeps a project fix
// next to a global one and checks every global reader prints the same bytes.
func TestGlobalOutputUnchangedByProjectRecords(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	reports := filepath.Join(h.home, "claude-weekly-insights")
	gid := byRule(h.coach(), coach.RuleHarness)[0].ID
	if _, err := h.apply("apply", gid, "--write"); err != nil {
		t.Fatal(err)
	}
	pid := h.projectFixID()

	var cf commonFlags
	fset := flag.NewFlagSet("t", flag.ContinueOnError)
	cf.bind(fset)
	if err := fset.Parse([]string{"--root", h.root, "--days", "7", "--end", "2026-01-10", "--include-scratch"}); err != nil {
		t.Fatal(err)
	}
	p, o, err := cf.resolve()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 20, 12, 0, 0, 0, time.UTC)
	checks := filepath.Join(reports, "coach", "checks.jsonl")
	capture := func() []string {
		t.Helper()
		jsonOut, err := captureStdout(t, func() error { return cmdCoach(h.args("--json")) })
		if err != nil {
			t.Fatal(err)
		}
		text, err := captureStdout(t, func() error { return cmdCoach(h.args()) })
		if err != nil {
			t.Fatal(err)
		}
		vs, err := runCoachCheck(p, o.Config, reports, h.claude, now)
		if err != nil {
			t.Fatal(err)
		}
		vj, _ := json.Marshal(vs)
		var hist bytes.Buffer
		if err := cmdCoachHistory(&hist, nil); err != nil {
			t.Fatal(err)
		}
		snaps, err := snapshot.List(p)
		if err != nil {
			t.Fatal(err)
		}
		nj, _ := json.Marshal(appliedNotes(reports, snaps))
		return []string{jsonOut, text, string(vj), hist.String(), string(nj)}
	}
	saved, _ := os.ReadFile(checks)
	before := capture()
	if !strings.Contains(before[2], gid) || !strings.Contains(before[3], gid) {
		t.Fatalf("the global fix is not in check or history:\n%s\n%s", before[2], before[3])
	}
	writeFile(t, checks, string(saved))
	globalLines := readFile(t, filepath.Join(reports, "coach", "applied.jsonl"))

	if _, err := h.apply("apply", pid, "--project", h.project, "--write"); err != nil {
		t.Fatal(err)
	}
	after := capture()
	for i, name := range []string{"coach --json", "coach", "coach check", "coach history", "appliedNotes"} {
		if after[i] != before[i] {
			t.Errorf("%s changed:\nbefore:\n%s\nafter:\n%s", name, before[i], after[i])
		}
	}
	all := readFile(t, filepath.Join(reports, "coach", "applied.jsonl"))
	if !strings.HasPrefix(all, globalLines) || strings.Count(all, "\n") != strings.Count(globalLines, "\n")+1 ||
		!strings.Contains(all[len(globalLines):], `"project":"`+h.project+`"`) {
		t.Errorf("applied.jsonl:\n%s", all)
	}
}
