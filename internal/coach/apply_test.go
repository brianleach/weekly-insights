package coach

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var applyNow = time.Date(2026, 11, 30, 9, 15, 0, 0, time.UTC)

// mdProposal is a valid R1 proposal for change, its ID computed as
// Validate requires.
func mdProposal(change string) Proposal {
	return Proposal{ID: proposalID(RuleCorrection, TargetClaudeMD, change), Rule: RuleCorrection, Title: "Recurring correction",
		Target: TargetClaudeMD, Change: change,
		Evidence: Evidence{Count: 2, Sessions: 2, Population: 12, Weeks: []WeekCount{{Window: "2026-11-29", Count: 2}},
			SessionIDs: []string{"s1"}, Quotes: []string{"q"}}}
}

// dirs returns a fake Claude config dir and reports dir, both temporary.
func dirs(t *testing.T) (Options, string, string) {
	t.Helper()
	claude, reports := t.TempDir(), t.TempDir()
	return Options{ClaudeDir: claude, ReportsDir: reports, Label: "2026-11-29", Now: applyNow}, claude, reports
}

func put(t *testing.T, path, s string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// onlyLock says whether p is the lock or a directory that holds nothing else.
func onlyLock(p string) bool {
	if held, _ := filepath.Glob(filepath.Join(p, "*")); len(held) == 1 {
		return onlyLock(held[0])
	}
	return filepath.Base(p) == lockFile
}

// tree is every path under root with its mode and contents, but for the lock
// and the directories made for it, which are all that a refused write leaves.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != root && onlyLock(p) {
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		v := fi.Mode().String()
		if !d.IsDir() {
			b, _ := os.ReadFile(p)
			v += string(b)
		}
		out[p] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDryRunWritesNothing(t *testing.T) {
	opt, claude, reports := dirs(t)
	put(t, filepath.Join(claude, "CLAUDE.md"), "# Mine\n\n- keep this\n", 0o644)
	put(t, filepath.Join(claude, "settings.json"), "{}\n", 0o600)
	before := []map[string]string{tree(t, claude), tree(t, reports)}
	out, err := Apply([]Proposal{mdProposal("- Run the tests."), mdProposal("- Keep commits small.")}, opt)
	if err != nil {
		t.Fatal(err)
	}
	after := []map[string]string{tree(t, claude), tree(t, reports)}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("dry run changed the trees:\n%v\n%v", before, after)
	}
	if len(out) != 2 || !strings.Contains(out[0].Diff, "+- Run the tests.\n") || !strings.Contains(out[1].Diff, "+- Keep commits small.\n") {
		t.Fatalf("diffs: %+v", out)
	}
	if out[0].SHA256 != "" || out[0].Backup != "" {
		t.Fatalf("dry run reported a write: %+v", out[0])
	}
}

func TestClaudeMDHeadingOnceAndStacking(t *testing.T) {
	opt, claude, _ := dirs(t)
	opt.Write = true
	path := filepath.Join(claude, "CLAUDE.md")
	put(t, path, "# Mine\n\n- keep this", 0o644)
	if _, err := Apply([]Proposal{mdProposal("- First.")}, opt); err != nil {
		t.Fatal(err)
	}
	opt.Now = applyNow.Add(time.Hour)
	if _, err := Apply([]Proposal{mdProposal("- Second.")}, opt); err != nil {
		t.Fatal(err)
	}
	want := "# Mine\n\n- keep this\n\n" + ManagedHeading + "\n\n" +
		"<!-- weekly-insights:" + mdProposal("- First.").ID + " 2026-11-30 -->\n- First.\n\n" +
		"<!-- weekly-insights:" + mdProposal("- Second.").ID + " 2026-11-30 -->\n- Second.\n"
	if got := get(t, path); got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v, want the original 0644", fi.Mode().Perm())
	}
	// A heading the user added after the managed section stays after it.
	put(t, path, want+"\n## Later\n\n- theirs\n", 0o644)
	opt.Now = applyNow.Add(2 * time.Hour)
	if _, err := Apply([]Proposal{mdProposal("- Third.")}, opt); err != nil {
		t.Fatal(err)
	}
	got := get(t, path)
	if !strings.HasSuffix(got, "- Second.\n\n<!-- weekly-insights:"+mdProposal("- Third.").ID+" 2026-11-30 -->\n- Third.\n\n## Later\n\n- theirs\n") ||
		strings.Count(got, ManagedHeading) != 1 {
		t.Fatalf("third block not stacked under the heading:\n%s", got)
	}
}

func TestClaudeMDCreatedAndReapplyNoOp(t *testing.T) {
	opt, claude, reports := dirs(t)
	opt.Write = true
	path := filepath.Join(claude, "CLAUDE.md")
	p := mdProposal("- First.")
	out, err := Apply([]Proposal{p}, opt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out[0].Diff, "--- /dev/null\n") || out[0].Backup != "" {
		t.Fatalf("outcome %+v", out[0])
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("created mode %v", fi.Mode().Perm())
	}
	content := get(t, path)
	out, err = Apply([]Proposal{p}, opt)
	if err != nil || !strings.Contains(out[0].Note, "already applied") || out[0].Diff != "" {
		t.Fatalf("re-apply: %+v %v", out, err)
	}
	put(t, path, content+"\n- Always Run the tests!\n", 0o600)
	out, _ = Apply([]Proposal{mdProposal("- always run the tests")}, opt)
	if !strings.Contains(out[0].Note, "already present") {
		t.Fatalf("text present: %+v", out[0])
	}
	if recs, _ := Records(reports); len(recs) != 1 {
		t.Fatalf("no-ops were recorded: %+v", recs)
	}
}

func TestBackupRecordAndHash(t *testing.T) {
	opt, claude, reports := dirs(t)
	opt.Write = true
	path := filepath.Join(claude, "CLAUDE.md")
	put(t, path, "# Mine\n", 0o640)
	out, err := Apply([]Proposal{mdProposal("- First.")}, opt)
	if err != nil {
		t.Fatal(err)
	}
	wantBackup := filepath.Join(reports, "coach", "backups", "20261130T091500Z", mdProposal("- First.").ID, "CLAUDE.md")
	if out[0].Backup != wantBackup || get(t, wantBackup) != "# Mine\n" {
		t.Fatalf("backup %q does not hold the pre-write file", out[0].Backup)
	}
	for _, p := range []string{wantBackup, filepath.Dir(wantBackup), filepath.Join(reports, "coach", "applied.jsonl")} {
		fi, _ := os.Stat(p)
		if want := map[bool]os.FileMode{true: 0o700, false: 0o600}[fi.IsDir()]; fi.Mode().Perm() != want {
			t.Fatalf("%s mode %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Fatalf("target mode %v, want 0640", fi.Mode().Perm())
	}
	recs, err := Records(reports)
	if err != nil || len(recs) != 1 {
		t.Fatalf("records %+v %v", recs, err)
	}
	r := recs[0]
	if r.Action != ActionApplied || r.ID != mdProposal("- First.").ID || r.Rule != RuleCorrection || r.Target != path ||
		r.AppliedAt == nil || !r.AppliedAt.Equal(applyNow) || r.Label != "2026-11-29" || r.Baseline == nil ||
		r.Baseline.Count != 2 || r.Backup != wantBackup || r.SHA256 != hashHex([]byte(get(t, path))) ||
		get(t, r.AppliedCopy) != get(t, path) {
		t.Fatalf("record %+v", r)
	}
	line := strings.TrimSpace(get(t, filepath.Join(reports, "coach", "applied.jsonl")))
	for _, f := range []string{`"id"`, `"rule"`, `"target"`, `"applied_at"`, `"label"`, `"baseline"`, `"backup"`, `"sha256"`} {
		if !strings.Contains(line, f) {
			t.Fatalf("record line lacks %s: %s", f, line)
		}
	}
}

func TestBaselineDropsQuotes(t *testing.T) {
	opt, _, reports := dirs(t)
	opt.Write = true
	if _, err := Apply([]Proposal{mdProposal("- First.")}, opt); err != nil {
		t.Fatal(err)
	}
	recs, _ := Records(reports)
	if b := recs[0].Baseline; b.Quotes != nil || b.SessionIDs != nil || b.Population != 12 || len(b.Weeks) != 1 {
		t.Fatalf("baseline %+v", b)
	}
}

func TestRevertRestoresAndRecords(t *testing.T) {
	opt, claude, reports := dirs(t)
	opt.Write = true
	md := filepath.Join(claude, "CLAUDE.md")
	put(t, md, "# Mine\n", 0o600)
	if _, err := Apply([]Proposal{mdProposal("- First.")}, opt); err != nil {
		t.Fatal(err)
	}
	dry := opt
	dry.Write = false
	o, err := Revert(mdProposal("- First.").ID, dry)
	if err != nil || !strings.Contains(o.Diff, "-- First.\n") || get(t, md) == "# Mine\n" {
		t.Fatalf("dry revert %+v %v", o, err)
	}
	if _, err := Revert(mdProposal("- First.").ID, opt); err != nil || get(t, md) != "# Mine\n" {
		t.Fatalf("revert: %v, file %q", err, get(t, md))
	}
	recs, _ := Records(reports)
	if len(recs) != 2 || recs[1].Action != ActionReverted || recs[1].RevertedAt == nil ||
		recs[1].SHA256 != hashHex([]byte("# Mine\n")) {
		t.Fatalf("records %+v", recs)
	}
	if _, err := Revert(mdProposal("- First.").ID, opt); err == nil || !strings.Contains(err.Error(), "already reverted") {
		t.Fatalf("second revert: %v", err)
	}
	if _, err := Revert("ffffffffffff", opt); err == nil {
		t.Fatal("revert of an unknown ID succeeded")
	}
}

// A file apply created is removed again by revert.
func TestRevertRemovesCreatedFile(t *testing.T) {
	opt, claude, reports := dirs(t)
	opt.Write = true
	md := filepath.Join(claude, "CLAUDE.md")
	if _, err := Apply([]Proposal{mdProposal("- First.")}, opt); err != nil {
		t.Fatal(err)
	}
	o, err := Revert(mdProposal("- First.").ID, opt)
	if _, statErr := os.Stat(md); err != nil || !os.IsNotExist(statErr) || !strings.Contains(o.Diff, "+++ /dev/null") {
		t.Fatalf("revert of a created file: %v %v", err, statErr)
	}
	if recs, _ := Records(reports); len(recs) != 2 || recs[1].SHA256 != "" || recs[1].Backup != "" {
		t.Fatalf("records %+v", recs)
	}
}

func TestRevertRefusesAfterManualEdit(t *testing.T) {
	opt, claude, reports := dirs(t)
	opt.Write = true
	md := filepath.Join(claude, "CLAUDE.md")
	if _, err := Apply([]Proposal{mdProposal("- First.")}, opt); err != nil {
		t.Fatal(err)
	}
	edited := get(t, md) + "- mine, added by hand\n"
	put(t, md, edited, 0o600)
	_, err := Revert(mdProposal("- First.").ID, opt)
	if err == nil || !strings.Contains(err.Error(), "+- mine, added by hand") {
		t.Fatalf("revert after an edit: %v", err)
	}
	if get(t, md) != edited {
		t.Fatal("refused revert changed the file")
	}
	if recs, _ := Records(reports); len(recs) != 1 {
		t.Fatalf("refused revert was recorded: %+v", recs)
	}
}

func TestSymlinkTargets(t *testing.T) {
	opt, claude, _ := dirs(t)
	opt.Write = true
	outside := filepath.Join(t.TempDir(), "CLAUDE.md")
	put(t, outside, "outside\n", 0o600)
	link := filepath.Join(claude, "CLAUDE.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply([]Proposal{mdProposal("- First.")}, opt); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("symlink out: %v", err)
	}
	if get(t, outside) != "outside\n" {
		t.Fatal("wrote through a symlink out of the dir")
	}
	// A link inside the dir is followed and survives.
	os.Remove(link)
	real := filepath.Join(claude, "real.md")
	put(t, real, "inside\n", 0o600)
	if err := os.Symlink("real.md", link); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply([]Proposal{mdProposal("- First.")}, opt); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&fs.ModeSymlink == 0 || !strings.Contains(get(t, real), "- First.") {
		t.Fatal("link inside the dir was not followed")
	}
}

func TestReadOnlyTarget(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("read-only test needs file modes to be enforced; root ignores them")
	}
	opt, claude, reports := dirs(t)
	opt.Write = true
	path := filepath.Join(claude, "CLAUDE.md")
	put(t, path, "# Mine\n", 0o400)
	if err := os.Chmod(claude, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(claude, 0o700) })
	if _, err := Apply([]Proposal{mdProposal("- First.")}, opt); err == nil {
		t.Fatal("write into a read-only dir succeeded")
	}
	if get(t, path) != "# Mine\n" {
		t.Fatal("target changed")
	}
	if recs, _ := Records(reports); len(recs) != 0 {
		t.Fatalf("failed write was recorded: %+v", recs)
	}
}

func TestEmptyDirsRefused(t *testing.T) {
	p := []Proposal{mdProposal("- First.")}
	if _, err := Apply(p, Options{ReportsDir: t.TempDir()}); err == nil {
		t.Fatal("empty Claude dir accepted")
	}
	if _, err := Apply(p, Options{ClaudeDir: t.TempDir()}); err == nil {
		t.Fatal("empty reports dir accepted")
	}
	if _, err := Revert("x", Options{}); err == nil {
		t.Fatal("revert with an empty reports dir accepted")
	}
	if _, _, err := LoadProposals("", ""); err == nil {
		t.Fatal("load with an empty reports dir accepted")
	}
	if _, err := Apply([]Proposal{{ID: "x", Target: "hooks"}}, Options{ClaudeDir: t.TempDir(), ReportsDir: t.TempDir()}); err == nil {
		t.Fatal("unknown target accepted")
	}
}

func TestLoadSelectLabel(t *testing.T) {
	reports := t.TempDir()
	if _, _, err := LoadProposals(reports, ""); err == nil {
		t.Fatal("no proposals accepted")
	}
	dir := filepath.Join(reports, "coach")
	os.MkdirAll(dir, 0o700)
	old, cur := filepath.Join(dir, "proposals-7d-2026-11-22.json"), filepath.Join(dir, "proposals-7d-2026-11-29.json")
	b, _ := json.Marshal(Result{Proposals: []Proposal{mdProposal("- A.")}})
	put(t, old, `{"proposals":[]}`, 0o600)
	put(t, cur, string(b), 0o600)
	os.Chtimes(old, applyNow, applyNow)
	os.Chtimes(cur, applyNow.Add(time.Hour), applyNow.Add(time.Hour))
	res, path, err := LoadProposals(reports, "")
	if err != nil || path != cur || len(res.Proposals) != 1 {
		t.Fatalf("newest: %s %v", path, err)
	}
	if LabelOf(path) != "2026-11-29" || LabelOf("other.json") != "" || LabelOf("proposals-x.json") != "" {
		t.Fatal("LabelOf")
	}
	if _, err := Select(res.Proposals, []string{"nope"}); err == nil || !strings.Contains(err.Error(), mdProposal("- A.").ID) {
		t.Fatalf("unknown ID error must list the valid ones: %v", err)
	}
	put(t, old, "not json", 0o600)
	if _, _, err := LoadProposals(reports, old); err == nil {
		t.Fatal("bad proposals file accepted")
	}
	if _, _, err := LoadProposals(reports, filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing proposals file accepted")
	}
}

func TestUnifiedDiff(t *testing.T) {
	if unifiedDiff("a", "b", []byte("x\n"), []byte("x\n")) != "" {
		t.Fatal("equal inputs gave a diff")
	}
	var a, b []string
	for i := 0; i < 20; i++ {
		a = append(a, string(rune('a'+i)))
		b = append(b, string(rune('a'+i)))
	}
	b[1], b[17] = "B", "R"
	got := unifiedDiff("a/f", "b/f", []byte(strings.Join(a, "\n")), []byte(strings.Join(b, "\n")))
	want := "--- a/f\n+++ b/f\n@@ -1,5 +1,5 @@\n a\n-b\n+B\n c\n d\n e\n@@ -15,6 +15,6 @@\n o\n p\n q\n-r\n+R\n s\n t\n\\ No newline at end of file\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if got := unifiedDiff("x", "y", nil, []byte("n\n")); got != "--- x\n+++ y\n@@ -0,0 +1,1 @@\n+n\n" {
		t.Fatalf("add to empty: %q", got)
	}
}

func TestAppendJSONLErrors(t *testing.T) {
	reports := t.TempDir()

	// The reports directory is a plain file, so coach/ cannot be created.
	plain := filepath.Join(reports, "afile")
	put(t, plain, "x", 0o600)
	if err := appendJSONL(plain, "applied.jsonl", Record{ID: "aaaaaaaaaaaa"}); err == nil {
		t.Fatal("append under a plain file succeeded")
	}

	// A symlink in place of the target is refused, and not followed.
	dir := filepath.Join(reports, "coach")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "elsewhere.jsonl")
	put(t, outside, "", 0o600)
	if err := os.Symlink(outside, filepath.Join(dir, "link.jsonl")); err != nil {
		t.Fatal(err)
	}
	err := appendJSONL(reports, "link.jsonl", Record{ID: "aaaaaaaaaaaa"})
	if err == nil || !strings.Contains(err.Error(), "it is a symlink") {
		t.Fatalf("symlink target: %v", err)
	}
	if get(t, outside) != "" {
		t.Fatal("wrote through the symlink")
	}

	// A value JSON cannot hold is an error, and no file is left behind.
	if err := appendJSONL(reports, "nope.jsonl", func() {}); err == nil {
		t.Fatal("unmarshalable value accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "nope.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("file created for a value that could not be marshalled: %v", err)
	}

	// A directory in place of the target cannot be opened for writing.
	if err := os.MkdirAll(filepath.Join(dir, "adir.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := appendJSONL(reports, "adir.jsonl", Record{ID: "aaaaaaaaaaaa"}); err == nil {
		t.Fatal("append onto a directory succeeded")
	}
}

// A failing write is reported, not swallowed; /dev/full always refuses one.
func TestAppendJSONLWriteFails(t *testing.T) {
	fi, err := os.Stat("/dev/full")
	if err != nil || fi.Mode()&fs.ModeCharDevice == 0 {
		t.Skip("/dev/full is not available on this platform")
	}
	reports := t.TempDir()
	name, err := filepath.Rel(filepath.Join(reports, "coach"), "/dev/full")
	if err != nil {
		t.Fatal(err)
	}
	err = appendJSONL(reports, name, Record{ID: "aaaaaaaaaaaa"})
	if err == nil || !strings.Contains(err.Error(), "/dev/full") {
		t.Fatalf("write to /dev/full: %v", err)
	}
}

// readTarget reports an error of its own for a path it cannot read, and for
// a file that vanishes between the read and the stat.
func TestReadTargetErrors(t *testing.T) {
	dir := t.TempDir()
	notDir := filepath.Join(dir, "file")
	put(t, notDir, "x\n", 0o600)
	b, mode, exists, err := readTarget(filepath.Join(notDir, "CLAUDE.md"))
	if err == nil || os.IsNotExist(err) || b != nil || mode != 0 || exists {
		t.Fatalf("path under a regular file: %q %v %v %v", b, mode, exists, err)
	}

	// A file removed after the read is an error, not an absent file: no
	// mode is reported and the caller is told to stop.
	path := filepath.Join(dir, "CLAUDE.md")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			os.WriteFile(path, []byte("hello\n"), 0o600)
			os.Remove(path)
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()
	hit := false
	for deadline := time.Now().Add(20 * time.Second); !hit && time.Now().Before(deadline); {
		b, mode, exists, err := readTarget(path)
		if err == nil {
			continue
		}
		if !os.IsNotExist(err) || b != nil || mode != 0 || exists {
			t.Fatalf("vanished file: %q %v %v %v", b, mode, exists, err)
		}
		hit = true
	}
	if !hit {
		t.Fatal("readTarget never reported an error for a file that vanished after the read")
	}
}
