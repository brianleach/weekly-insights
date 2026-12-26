package coach

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// projectFix is a synthetic home for applying a project fix: a Claude config
// directory with its own CLAUDE.md, a reports directory, and a project
// directory DIR (as given) that holds an existing CLAUDE.md.
type projectFix struct {
	home, claude, reports, dir string
	opt                        Options
}

func newProjectFix(t *testing.T) *projectFix {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	f := &projectFix{home: home, claude: filepath.Join(home, ".claude"),
		reports: filepath.Join(home, "claude-weekly-insights"), dir: filepath.Join(home, "work", "demo-app")}
	for _, d := range []string{f.claude, f.dir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	put(t, filepath.Join(f.claude, "CLAUDE.md"), "# Global\n", 0o600)
	put(t, filepath.Join(f.dir, "CLAUDE.md"), "# Demo app\n\n- Use the make targets.\n", 0o640)
	f.opt = Options{ClaudeDir: f.claude, ReportsDir: f.reports, Project: f.dir, Label: "2026-11-29", Days: 7, Now: applyNow}
	return f
}

// fixFor is a valid project proposal for project.
func fixFor(project, change string) Proposal {
	p := Proposal{Rule: RuleHarness, Title: "Read before editing", Target: TargetProjectClaudeMD, Project: project,
		Change: change, Risk: "low",
		Evidence: Evidence{Count: 6, Sessions: 1, Population: 3, Weeks: []WeekCount{{Window: "2026-11-29", Count: 6}},
			SessionIDs: []string{"s1"}, Quotes: []string{"q"}}}
	p.ID = idOf(p)
	return p
}

func (f *projectFix) fix() Proposal {
	return fixFor(f.dir, "- Read a file before editing or overwriting it.")
}

func (f *projectFix) real(t *testing.T) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(r, "CLAUDE.md")
}

// lines is applied.jsonl as raw lines.
func lines(t *testing.T, reports string) []string {
	t.Helper()
	fh, err := os.Open(filepath.Join(reports, "coach", "applied.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	var out []string
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

func TestProjectApplyDryRunWritesNothing(t *testing.T) {
	f := newProjectFix(t)
	before := tree(t, f.home)
	out, err := Apply([]Proposal{f.fix()}, f.opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Path != f.real(t) || !strings.Contains(out[0].Diff, "+++ b/CLAUDE.md") ||
		!strings.Contains(out[0].Diff, "+"+ManagedHeading) || !strings.Contains(out[0].Diff, " - Use the make targets.") {
		t.Fatalf("out %+v", out)
	}
	if strings.Contains(out[0].Diff, "# Global") {
		t.Errorf("the diff read the global CLAUDE.md:\n%s", out[0].Diff)
	}
	if fmt.Sprint(tree(t, f.home)) != fmt.Sprint(before) {
		t.Errorf("a dry run changed the home")
	}
}

func TestProjectApplyWriteBackupRecord(t *testing.T) {
	f := newProjectFix(t)
	p := f.fix()
	old := get(t, filepath.Join(f.dir, "CLAUDE.md"))
	globalBefore := get(t, filepath.Join(f.claude, "CLAUDE.md"))
	f.opt.Write = true
	out, err := Apply([]Proposal{p}, f.opt)
	if err != nil {
		t.Fatal(err)
	}
	md := get(t, filepath.Join(f.dir, "CLAUDE.md"))
	if strings.Count(md, ManagedHeading) != 1 || !strings.HasPrefix(md, old) || !strings.Contains(md, p.Change) {
		t.Errorf("CLAUDE.md:\n%s", md)
	}
	if fi, _ := os.Stat(filepath.Join(f.dir, "CLAUDE.md")); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640 kept", fi.Mode().Perm())
	}
	if get(t, filepath.Join(f.claude, "CLAUDE.md")) != globalBefore {
		t.Errorf("the global CLAUDE.md changed")
	}
	wantBackup := filepath.Join(f.reports, "coach", "backups", "20261130T091500Z", p.ID, "CLAUDE.md")
	if out[0].Backup != wantBackup || get(t, wantBackup) != old {
		t.Errorf("backup %q", out[0].Backup)
	}
	ls := lines(t, f.reports)
	if len(ls) != 1 {
		t.Fatalf("%d lines", len(ls))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(ls[0]), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"action", "id", "rule", "target", "applied_at", "label", "days", "title", "change",
		"baseline", "backup", "applied_copy", "sha256", "project"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("record lacks %s: %s", k, ls[0])
		}
	}
	var r Record
	if err := json.Unmarshal([]byte(ls[0]), &r); err != nil {
		t.Fatal(err)
	}
	if r.Action != ActionApplied || r.ID != p.ID || r.Rule != p.Rule || r.Target != f.real(t) || r.Project != f.dir ||
		r.AppliedAt == nil || !r.AppliedAt.Equal(applyNow) || r.Label != "2026-11-29" || r.Days != 7 ||
		r.Title != p.Title || r.Change != p.Change || r.Baseline == nil || r.Baseline.Count != 6 ||
		r.Baseline.Quotes != nil || r.Backup != wantBackup || r.SHA256 != out[0].SHA256 {
		t.Errorf("record %+v", r)
	}
	if hashHex([]byte(get(t, r.AppliedCopy))) != r.SHA256 || hashHex([]byte(md)) != r.SHA256 {
		t.Errorf("applied copy or file does not hash to %s", r.SHA256)
	}
	again, err := Apply([]Proposal{p}, f.opt)
	if err != nil || len(again) != 1 || !strings.Contains(again[0].Note, "already applied") {
		t.Fatalf("second apply %+v, %v", again, err)
	}
	if get(t, filepath.Join(f.dir, "CLAUDE.md")) != md || len(lines(t, f.reports)) != 1 {
		t.Errorf("second apply wrote")
	}
}

// TestProjectAppliesTextOnlyGlobalHas writes a fix to the project even when
// the global CLAUDE.md already carries its text: only the project file is read.
func TestProjectAppliesTextOnlyGlobalHas(t *testing.T) {
	f := newProjectFix(t)
	put(t, filepath.Join(f.claude, "CLAUDE.md"), "# Global\n\n"+f.fix().Change+"\n", 0o600)
	out, err := Apply([]Proposal{f.fix()}, f.opt)
	if err != nil || len(out) != 1 || out[0].Note != "" || out[0].Diff == "" {
		t.Fatalf("out %+v, %v", out, err)
	}
}

func TestProjectApplyCreatesAndRevertRemoves(t *testing.T) {
	f := newProjectFix(t)
	md := filepath.Join(f.dir, "CLAUDE.md")
	if err := os.Remove(md); err != nil {
		t.Fatal(err)
	}
	f.opt.Write = true
	out, err := Apply([]Proposal{f.fix()}, f.opt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out[0].Diff, "--- /dev/null\n") || out[0].Backup != "" {
		t.Errorf("out %+v", out[0])
	}
	if fi, err := os.Stat(md); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("created %v, %v", fi, err)
	}
	if r, _ := ProjectRecords(f.reports, f.dir); len(r) != 1 || r[0].Backup != "" {
		t.Fatalf("records %+v", r)
	}
	if _, err := Revert(f.fix().ID, f.opt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(md); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("revert left %s: %v", md, err)
	}
}

func TestProjectRevertRestoresAndRefusesAfterEdit(t *testing.T) {
	f := newProjectFix(t)
	md := filepath.Join(f.dir, "CLAUDE.md")
	old := get(t, md)
	f.opt.Write = true
	applied, err := Apply([]Proposal{f.fix()}, f.opt)
	if err != nil {
		t.Fatal(err)
	}
	f.opt.Write = false
	before := tree(t, f.home)
	o, err := Revert(f.fix().ID, f.opt)
	if err != nil || !strings.Contains(o.Diff, "-"+ManagedHeading) || o.Path != f.real(t) {
		t.Fatalf("revert dry run %+v, %v", o, err)
	}
	if fmt.Sprint(tree(t, f.home)) != fmt.Sprint(before) {
		t.Errorf("a revert dry run changed the home")
	}
	f.opt.Write = true
	if _, err := Revert(f.fix().ID, f.opt); err != nil {
		t.Fatal(err)
	}
	if get(t, md) != old || get(t, applied[0].Backup) != old {
		t.Errorf("not restored: %q", get(t, md))
	}
	recs, err := ProjectRecords(f.reports, f.dir)
	if err != nil || len(recs) != 2 || recs[1].Action != ActionReverted || recs[1].Project != f.dir || recs[1].Target != f.real(t) {
		t.Fatalf("records %+v, %v", recs, err)
	}
	if _, err := Revert(f.fix().ID, f.opt); err == nil || !strings.Contains(err.Error(), "already reverted") {
		t.Errorf("second revert: %v", err)
	}

	// Apply again, edit by hand, and the revert refuses with the edit.
	f.opt.Now = applyNow.Add(time.Minute)
	if _, err := Apply([]Proposal{f.fix()}, f.opt); err != nil {
		t.Fatal(err)
	}
	put(t, md, get(t, md)+"- my own line\n", 0o640)
	edited := get(t, md)
	_, err = Revert(f.fix().ID, f.opt)
	if err == nil || !strings.Contains(err.Error(), "changed after it was applied") || !strings.Contains(err.Error(), "+- my own line") {
		t.Fatalf("err %v", err)
	}
	if get(t, md) != edited {
		t.Errorf("a refused revert wrote")
	}
}

func TestProjectApplyTargetRefusals(t *testing.T) {
	f := newProjectFix(t)
	f.opt.Write = true
	noProject := f.opt
	noProject.Project = ""
	allow := Proposal{Rule: RuleDenied, Title: "Allow ls", Target: TargetSettingsAllow, Change: "Bash(ls:*)",
		Evidence: Evidence{Count: 3}}
	allow.ID = proposalID(allow.Rule, allow.Target, allow.Change)
	put(t, filepath.Join(f.claude, "settings.json"), "{}\n", 0o600)
	other := fixFor(filepath.Join(f.home, "work", "other"), "- Read a file before editing or overwriting it.")
	before := tree(t, f.home)
	for name, c := range map[string]struct {
		p    Proposal
		opt  Options
		want string
	}{
		"no --project":    {f.fix(), noProject, f.fix().ID + ": project proposals need --project " + f.dir},
		"other project":   {other, f.opt, other.ID + ": " + other.ID + " is a proposal for " + other.Project + ", not " + f.dir},
		"global md":       {mdProposal("- Run the tests."), f.opt, "targets the global CLAUDE.md; run coach apply without --project"},
		"global settings": {allow, f.opt, "targets the global settings.json; run coach apply without --project"},
	} {
		out, err := Apply([]Proposal{c.p}, c.opt)
		if err == nil || !strings.Contains(err.Error(), c.want) || len(out) != 0 {
			t.Errorf("%s: out %+v, err %v, want %q", name, out, err, c.want)
		}
	}
	if fmt.Sprint(tree(t, f.home)) != fmt.Sprint(before) {
		t.Errorf("a refused apply changed the home")
	}
}

// TestProjectTargetResolutionRefusals covers every way DIR or DIR/CLAUDE.md
// can fail to be the project's own file. Each is refused before any diff,
// for a dry run and --write alike, with nothing written.
func TestProjectTargetResolutionRefusals(t *testing.T) {
	cases := map[string]struct {
		setup func(t *testing.T, f *projectFix)
		want  string
	}{
		"DIR missing": {func(t *testing.T, f *projectFix) {
			if err := os.RemoveAll(f.dir); err != nil {
				t.Fatal(err)
			}
		}, "resolving --project"},
		"DIR a dangling symlink": {func(t *testing.T, f *projectFix) {
			relink(t, filepath.Join(f.home, "nowhere"), f.dir)
		}, "resolving --project"},
		"DIR a regular file": {func(t *testing.T, f *projectFix) {
			if err := os.RemoveAll(f.dir); err != nil {
				t.Fatal(err)
			}
			put(t, f.dir, "not a dir\n", 0o600)
		}, "is not a directory"},
		"DIR a symlink to the Claude dir": {func(t *testing.T, f *projectFix) {
			relink(t, f.claude, f.dir)
		}, "resolves to the Claude config directory"},
		"CLAUDE.md a symlink to the global one": {func(t *testing.T, f *projectFix) {
			relink(t, filepath.Join(f.claude, "CLAUDE.md"), filepath.Join(f.dir, "CLAUDE.md"))
		}, "outside"},
		"CLAUDE.md a symlink to a file outside DIR": {func(t *testing.T, f *projectFix) {
			put(t, filepath.Join(f.home, "elsewhere.md"), "# Elsewhere\n", 0o600)
			relink(t, filepath.Join(f.home, "elsewhere.md"), filepath.Join(f.dir, "CLAUDE.md"))
		}, "outside"},
		"CLAUDE.md a hard link to the global one": {func(t *testing.T, f *projectFix) {
			md := filepath.Join(f.dir, "CLAUDE.md")
			if err := os.Remove(md); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(filepath.Join(f.claude, "CLAUDE.md"), md); err != nil {
				t.Skipf("this filesystem cannot hard link: %v", err)
			}
		}, "is the global CLAUDE.md"},
		// The Claude dir inside DIR: the link stays inside DIR, so only the
		// same-file check stands between it and the global CLAUDE.md.
		"CLAUDE.md a symlink to the global one inside DIR": {func(t *testing.T, f *projectFix) {
			f.claude = filepath.Join(f.dir, ".claude")
			f.opt.ClaudeDir = f.claude
			if err := os.MkdirAll(f.claude, 0o700); err != nil {
				t.Fatal(err)
			}
			put(t, filepath.Join(f.claude, "CLAUDE.md"), "# Global\n", 0o600)
			relink(t, filepath.Join(f.claude, "CLAUDE.md"), filepath.Join(f.dir, "CLAUDE.md"))
		}, "is the global CLAUDE.md"},
	}
	for name, c := range cases {
		for _, write := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s write=%v", name, write), func(t *testing.T) {
				f := newProjectFix(t)
				c.setup(t, f)
				f.opt.Write = write
				before := tree(t, f.home)
				out, err := Apply([]Proposal{f.fix()}, f.opt)
				if err == nil || !strings.Contains(err.Error(), c.want) || len(out) != 0 {
					t.Fatalf("out %+v, err %v, want %q", out, err, c.want)
				}
				if fmt.Sprint(tree(t, f.home)) != fmt.Sprint(before) {
					t.Errorf("a refused apply changed the home")
				}
			})
		}
	}
}

// relink replaces path with a symlink to target.
func relink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// TestProjectTargetSymlinksAccepted follows a link that stays inside DIR,
// keeping the link, and resolves DIR itself when it is a link to another
// ordinary directory: the record names the real file and the DIR as given.
func TestProjectTargetSymlinksAccepted(t *testing.T) {
	t.Run("CLAUDE.md a link inside DIR", func(t *testing.T) {
		f := newProjectFix(t)
		md := filepath.Join(f.dir, "CLAUDE.md")
		realMD := filepath.Join(f.dir, "docs", "agents.md")
		if err := os.MkdirAll(filepath.Dir(realMD), 0o700); err != nil {
			t.Fatal(err)
		}
		put(t, realMD, "# Agents\n", 0o600)
		relink(t, filepath.Join("docs", "agents.md"), md)
		f.opt.Write = true
		if _, err := Apply([]Proposal{f.fix()}, f.opt); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Lstat(md); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the link did not survive: %v, %v", fi, err)
		}
		if !strings.Contains(get(t, realMD), ManagedHeading) {
			t.Errorf("the real file did not change")
		}
		recs, _ := ProjectRecords(f.reports, f.dir)
		wantTarget, _ := filepath.EvalSymlinks(realMD)
		if len(recs) != 1 || recs[0].Target != wantTarget {
			t.Errorf("records %+v, want target %s", recs, wantTarget)
		}
	})
	t.Run("DIR a link to another project", func(t *testing.T) {
		f := newProjectFix(t)
		realDir := filepath.Join(f.home, "src", "demo-app")
		if err := os.MkdirAll(filepath.Dir(realDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(f.dir, realDir); err != nil {
			t.Fatal(err)
		}
		relink(t, realDir, f.dir)
		f.opt.Write = true
		out, err := Apply([]Proposal{f.fix()}, f.opt)
		if err != nil {
			t.Fatal(err)
		}
		resolved, _ := filepath.EvalSymlinks(realDir)
		want := filepath.Join(resolved, "CLAUDE.md")
		recs, _ := ProjectRecords(f.reports, f.dir)
		if out[0].Path != want || len(recs) != 1 || recs[0].Target != want || recs[0].Project != f.dir {
			t.Errorf("out %+v, records %+v, want target %s", out, recs, want)
		}
		if _, err := Revert(f.fix().ID, f.opt); err != nil {
			t.Errorf("revert through the same link: %v", err)
		}
	})
}

func TestLoadProjectProposals(t *testing.T) {
	f := newProjectFix(t)
	dir := filepath.Join(f.reports, "coach", "projects", ProjectKey(f.dir))
	if _, _, err := LoadProjectProposals(f.reports, f.dir, ""); err == nil ||
		err.Error() != "no proposals for "+f.dir+" in "+dir+"; run weekly-insights coach --project "+f.dir+" first" {
		t.Fatalf("none: %v", err)
	}
	save := func(path string, r Result) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(r)
		put(t, path, string(b), 0o600)
	}
	mine := filepath.Join(dir, "proposals-7d-2026-11-29.json")
	save(mine, Result{Proposals: []Proposal{f.fix()}, Project: f.dir})
	r, path, err := LoadProjectProposals(f.reports, f.dir, "")
	if err != nil || path != mine || len(r.Proposals) != 1 {
		t.Fatalf("found %s, %+v, %v", path, r, err)
	}
	if _, _, err := LoadProposals(f.reports, ""); err == nil || !strings.Contains(err.Error(), "no proposals in") {
		t.Errorf("the global load found a project file: %v", err)
	}
	other := filepath.Join(f.home, "work", "other")
	theirs := filepath.Join(dir, "proposals-7d-2026-11-30.json")
	save(theirs, Result{Proposals: []Proposal{}, Project: other})
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(theirs, later, later); err != nil {
		t.Fatal(err)
	}
	want := theirs + " holds proposals for " + other + ", not " + f.dir
	if _, _, err := LoadProjectProposals(f.reports, f.dir, ""); err == nil || err.Error() != want {
		t.Errorf("found other: %v", err)
	}
	if _, _, err := LoadProjectProposals(f.reports, f.dir, theirs); err == nil || err.Error() != want {
		t.Errorf("named other: %v", err)
	}
	global := filepath.Join(f.reports, "coach", "proposals-7d-2026-11-29.json")
	save(global, Result{Proposals: []Proposal{}})
	if _, _, err := LoadProjectProposals(f.reports, f.dir, global); err == nil ||
		err.Error() != global+" holds proposals for no project (global proposals), not "+f.dir {
		t.Errorf("named global: %v", err)
	}
	if _, _, err := LoadProjectProposals(f.reports, "", ""); err == nil || err.Error() != "project is empty" {
		t.Errorf("empty project: %v", err)
	}
	if _, _, err := LoadProjectProposals("", f.dir, ""); err == nil || err.Error() != "reports directory is empty" {
		t.Errorf("empty reports: %v", err)
	}
	if _, _, err := LoadProjectProposals(f.reports, f.dir, filepath.Join(dir, "missing.json")); err == nil {
		t.Errorf("a missing named file loaded")
	}
	if ProjectKey(f.dir+"/") != ProjectKey(f.dir) || len(ProjectKey(f.dir)) != 12 {
		t.Errorf("key %s", ProjectKey(f.dir))
	}
}

func TestRecordsSplitGlobalAndProject(t *testing.T) {
	reports := t.TempDir()
	at := &applyNow
	for _, r := range []Record{
		{Action: ActionApplied, ID: "g1", Target: "/c/CLAUDE.md"},
		{Action: ActionApplied, ID: "a1", Target: "/a/CLAUDE.md", Project: "/a"},
		{Action: ActionApplied, ID: "b1", Target: "/b/CLAUDE.md", Project: "/b"},
		{Action: ActionReverted, ID: "a1", Target: "/a/CLAUDE.md", Project: "/a"},
		{Action: ActionApplied, ID: "g2", Target: "/c/CLAUDE.md"},
		{Action: ActionApplied, ID: "a2", Target: "/a/CLAUDE.md", Project: "/a", AppliedAt: at},
	} {
		if err := appendRecord(reports, appliedFile, r); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(rs []Record) string {
		var s []string
		for _, r := range rs {
			s = append(s, r.Action+":"+r.ID)
		}
		return strings.Join(s, " ")
	}
	g, err := Records(reports)
	if err != nil || ids(g) != "applied:g1 applied:g2" {
		t.Errorf("Records %s, %v", ids(g), err)
	}
	a, err := ProjectRecords(reports, "/a")
	if err != nil || ids(a) != "applied:a1 reverted:a1 applied:a2" {
		t.Errorf("ProjectRecords /a %s, %v", ids(a), err)
	}
	if b, _ := ProjectRecords(reports, "/b"); ids(b) != "applied:b1" {
		t.Errorf("ProjectRecords /b %s", ids(b))
	}
	if _, err := ProjectRecords(reports, ""); err == nil || err.Error() != "project is empty" {
		t.Errorf("empty project: %v", err)
	}
	if _, err := ProjectRecords("", "/a"); err == nil {
		t.Errorf("empty reports dir read")
	}
	if got := ids(Active(a)); got != "applied:a2" {
		t.Errorf("Active over a project list: %s", got)
	}
}

// TestGlobalRecordHasNoProjectField keeps a global applied line as it was.
func TestGlobalRecordHasNoProjectField(t *testing.T) {
	opt, claude, reports := dirs(t)
	put(t, filepath.Join(claude, "CLAUDE.md"), "# Mine\n", 0o600)
	opt.Write = true
	if _, err := Apply([]Proposal{mdProposal("- Run the tests.")}, opt); err != nil {
		t.Fatal(err)
	}
	ls := lines(t, reports)
	if len(ls) != 1 || strings.Contains(ls[0], `"project"`) {
		t.Errorf("global line %v", ls)
	}
}

func TestProjectRevertRefusals(t *testing.T) {
	t.Run("global revert of a project fix", func(t *testing.T) {
		f := newProjectFix(t)
		f.opt.Write = true
		if _, err := Apply([]Proposal{f.fix()}, f.opt); err != nil {
			t.Fatal(err)
		}
		global := f.opt
		global.Project = ""
		before := tree(t, f.home)
		id := f.fix().ID
		_, err := Revert(id, global)
		want := id + " is a fix for project " + f.dir + "; run coach revert --project " + f.dir + " " + id
		if err == nil || err.Error() != want {
			t.Errorf("err %v, want %q", err, want)
		}
		if fmt.Sprint(tree(t, f.home)) != fmt.Sprint(before) {
			t.Errorf("a refused revert changed the home")
		}
	})
	t.Run("no record for DIR", func(t *testing.T) {
		f := newProjectFix(t)
		f.opt.Write = true
		other := f.opt
		other.Project = filepath.Join(f.home, "work", "other")
		if err := os.MkdirAll(other.Project, 0o700); err != nil {
			t.Fatal(err)
		}
		p := fixFor(other.Project, f.fix().Change)
		if _, err := Apply([]Proposal{p}, other); err != nil {
			t.Fatal(err)
		}
		if _, err := Revert(p.ID, f.opt); err == nil || err.Error() != "no applied record for "+p.ID {
			t.Errorf("err %v", err)
		}
	})
	for name, c := range map[string]struct {
		change func(t *testing.T, f *projectFix)
		want   string
	}{
		"DIR re-pointed to the Claude dir": {func(t *testing.T, f *projectFix) {
			relink(t, f.claude, f.dir)
		}, "resolves to the Claude config directory"},
		"CLAUDE.md now a link out of DIR": {func(t *testing.T, f *projectFix) {
			md := filepath.Join(f.dir, "CLAUDE.md")
			put(t, filepath.Join(f.home, "moved.md"), get(t, md), 0o600)
			relink(t, filepath.Join(f.home, "moved.md"), md)
		}, "outside"},
		"CLAUDE.md now a link to another file in DIR": {func(t *testing.T, f *projectFix) {
			md := filepath.Join(f.dir, "CLAUDE.md")
			put(t, filepath.Join(f.dir, "same.md"), get(t, md), 0o640)
			relink(t, "same.md", md)
		}, "now resolves to"},
		"empty Claude dir": {func(t *testing.T, f *projectFix) {
			f.opt.ClaudeDir = ""
		}, "the Claude config directory is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFix(t)
			f.opt.Write = true
			if _, err := Apply([]Proposal{f.fix()}, f.opt); err != nil {
				t.Fatal(err)
			}
			c.change(t, f)
			before := tree(t, f.home)
			o, err := Revert(f.fix().ID, f.opt)
			if err == nil || !strings.Contains(err.Error(), c.want) || o.Diff != "" {
				t.Fatalf("out %+v, err %v, want %q", o, err, c.want)
			}
			if fmt.Sprint(tree(t, f.home)) != fmt.Sprint(before) {
				t.Errorf("a refused revert changed the home")
			}
		})
	}
}
