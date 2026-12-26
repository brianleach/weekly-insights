//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package coach

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// job is what a helper process does with a pair of directories.
type job struct {
	Claude, Reports string
	// Fix is the one of threeFixes to apply. Hold takes the lock instead, and
	// Stop stops the apply right before it replaces the file.
	Fix  int
	Hold bool
	Stop bool
}

// TestHelperProcess is no test: it is a second coach command for the tests
// below, and stays for many jobs, so that two of them start together.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("COACH_TEST_HELPER") == "" {
		t.Skip("other tests start it")
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var j job
		if err := json.Unmarshal(in.Bytes(), &j); err != nil {
			t.Fatal(err)
		}
		if j.Hold {
			held, err := lock(j.Reports)
			fmt.Println("reply", err)
			in.Scan()
			held.Close()
			continue
		}
		if j.Stop {
			afterLook = func() {
				fmt.Println("reply stopped")
				in.Scan()
			}
		}
		_, err := Apply([]Proposal{threeFixes[j.Fix]}, Options{ClaudeDir: j.Claude, ReportsDir: j.Reports, Now: applyNow, Write: true})
		fmt.Println("reply", err)
	}
}

type helper struct {
	t   *testing.T
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Scanner
}

func startHelper(t *testing.T) *helper {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "COACH_TEST_HELPER=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		cmd.Wait()
	})
	return &helper{t, cmd, in, bufio.NewScanner(out)}
}

func (h *helper) start(j job) {
	h.t.Helper()
	b, err := json.Marshal(j)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.in.Write(append(b, '\n')); err != nil {
		h.t.Fatal(err)
	}
}

func (h *helper) reply() string {
	h.t.Helper()
	for h.out.Scan() {
		if s, ok := strings.CutPrefix(h.out.Text(), "reply "); ok {
			return s
		}
	}
	h.t.Fatal("the helper is gone")
	return ""
}

// Two processes apply at the same moment and in the same second, 500 times the
// same fix and 500 times two different ones. Every fix they report is in the
// file and on record, with the file as it was before it.
func TestTwoCommandsAtOnce(t *testing.T) {
	a, b := startHelper(t), startHelper(t)
	for name, fixes := range map[string][]int{"the same fix": {0, 0}, "two fixes": {0, 1}} {
		t.Run(name, func(t *testing.T) {
			lost := 0
			for range 500 {
				_, claude, reports := dirs(t)
				md := filepath.Join(claude, "CLAUDE.md")
				put(t, md, "# Mine\n", 0o600)
				a.start(job{Claude: claude, Reports: reports, Fix: fixes[0]})
				b.start(job{Claude: claude, Reports: reports, Fix: fixes[1]})
				if ra, rb := a.reply(), b.reply(); ra != "<nil>" || rb != "<nil>" {
					t.Fatalf("%s, %s", ra, rb)
				}
				if err := bothThere(reports, md, fixes); err != nil {
					t.Log(err)
					lost++
				}
			}
			if lost > 0 {
				t.Errorf("lost in %d of 500 pairs", lost)
			}
		})
	}
}

func bothThere(reports, md string, fixes []int) error {
	recs, err := Records(reports)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, i := range fixes {
		want[threeFixes[i].ID] = true
	}
	if len(recs) != len(want) {
		return fmt.Errorf("%d records, not %d", len(recs), len(want))
	}
	now, err := os.ReadFile(md)
	if err != nil {
		return err
	}
	was := "# Mine\n"
	for _, r := range recs {
		backup, err := os.ReadFile(r.Backup)
		if err != nil {
			return err
		}
		applied, err := os.ReadFile(r.AppliedCopy)
		if err != nil {
			return err
		}
		if !want[r.ID] || string(backup) != was || hashHex(applied) != r.SHA256 || !strings.Contains(string(now), r.Change) {
			return fmt.Errorf("%s: copies %q and %q, the file holds %q", r.ID, backup, applied, now)
		}
		was = string(applied)
	}
	if was != string(now) {
		return fmt.Errorf("the file holds %q, on record is %q", now, was)
	}
	return nil
}

func shortWait(t *testing.T) {
	was := lockWait
	lockWait = 30 * time.Millisecond
	t.Cleanup(func() { lockWait = was })
}

func hold(t *testing.T, opt Options) *os.File {
	t.Helper()
	held, err := lock(opt.ReportsDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { held.Close() })
	return held
}

// Every command that writes waits for the lock, then writes nothing.
func TestACommandRefusesBesideAnother(t *testing.T) {
	shortWait(t)
	busy := func(t *testing.T, opt Options, run func() error) {
		t.Helper()
		held := hold(t, opt)
		claude, reports := tree(t, opt.ClaudeDir), tree(t, opt.ReportsDir)
		if err := run(); !errors.Is(err, errBusy) {
			t.Fatalf("%v", err)
		}
		if !reflect.DeepEqual(tree(t, opt.ClaudeDir), claude) || !reflect.DeepEqual(tree(t, opt.ReportsDir), reports) {
			t.Error("the refusal wrote")
		}
		held.Close()
		if err := run(); err != nil {
			t.Errorf("once the other one is done: %v", err)
		}
	}
	forEachWriter(t, func(t *testing.T, w writer) { busy(t, w.opt, w.run) })
	t.Run("accept", func(t *testing.T) {
		opt, claude, _ := dirs(t)
		opt.Write = true
		md := filepath.Join(claude, "CLAUDE.md")
		applyAll(t, opt, threeFixes[0])
		put(t, md, strings.Replace(get(t, md), threeFixes[0].Change, "- By hand.", 1), 0o600)
		busy(t, opt, func() error { _, err := Accept(threeFixes[0].ID, opt); return err })
	})
	t.Run("track", func(t *testing.T) {
		opt, _ := trackOptions(t, ownText+"\n")
		opt.Write = true
		p := problem(t, "edit_before_read")
		rec, err := NewTracked(ownText, p, opt.Now, opt)
		if err != nil {
			t.Fatal(err)
		}
		busy(t, opt, func() error { return SaveTracked(rec, ownText, p, opt) })
	})
	t.Run("untrack", func(t *testing.T) {
		opt, _ := trackOptions(t, ownText+"\n")
		opt.Write = true
		rec := tracked(t, opt, ownText)
		busy(t, opt, func() error { _, err := Untrack(rec.ID, opt); return err })
	})
}

func TestADryRunNeedsNoLock(t *testing.T) {
	shortWait(t)
	opt, _, _ := dirs(t)
	hold(t, opt)
	if _, err := Apply(threeFixes, opt); err != nil {
		t.Error(err)
	}
}

func TestACommandWaitsForAnother(t *testing.T) {
	opt, _, _ := dirs(t)
	opt.Write = true
	held := hold(t, opt)
	time.AfterFunc(100*time.Millisecond, func() { held.Close() })
	if _, err := Apply(threeFixes, opt); err != nil {
		t.Error(err)
	}
}

// The system releases the lock of a command that was killed.
func TestAKilledCommandHoldsNothing(t *testing.T) {
	shortWait(t)
	opt, claude, reports := dirs(t)
	opt.Write = true
	h := startHelper(t)
	h.start(job{Claude: claude, Reports: reports, Hold: true})
	if r := h.reply(); r != "<nil>" {
		t.Fatal(r)
	}
	if _, err := Apply(threeFixes, opt); !errors.Is(err, errBusy) {
		t.Fatalf("%v", err)
	}
	if err := h.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	h.cmd.Wait()
	if _, err := Apply(threeFixes, opt); err != nil {
		t.Error(err)
	}
}

// A lock that fails for another reason than a command that holds it is an
// error at once, and not taken for one that is held.
func TestALockThatFails(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), lockFile))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got, err := tryLock(f); got || !errors.Is(err, syscall.EBADF) {
		t.Errorf("%v, %v", got, err)
	}
	start := time.Now()
	if err := waitLock(f); !errors.Is(err, syscall.EBADF) || !strings.HasPrefix(err.Error(), "locking "+f.Name()+": ") {
		t.Errorf("%v", err)
	}
	if took := time.Since(start); took > lockWait/2 {
		t.Errorf("waited %v", took)
	}
}

func TestSettled(t *testing.T) {
	shortWait(t)
	opt, _, reports := dirs(t)
	calls := 0
	read := func() error { calls++; return nil }
	if err := Settled(reports, read); err != nil || calls != 1 || len(tree(t, reports)) != 1 {
		t.Errorf("without records: %v, %d calls", err, calls)
	}
	if left, _ := os.ReadDir(reports); len(left) != 0 {
		t.Errorf("reading made %v", left)
	}
	held := hold(t, opt)
	if err := Settled(reports, read); !errors.Is(err, errBusy) || calls != 1 {
		t.Errorf("beside a command: %v, %d calls", err, calls)
	}
	held.Close()
	if err := Settled(reports, func() error {
		_, err := lock(reports)
		return err
	}); !errors.Is(err, errBusy) {
		t.Errorf("a command can write while this reads: %v", err)
	}
	// No command can take this lock, so none can write.
	path := filepath.Join(reports, "coach", lockFile)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Settled(reports, read); err != nil || calls != 2 {
		t.Errorf("without a lock: %v, %d calls", err, calls)
	}
}

// killed is the ID of a process that is gone, after it stopped in an apply of
// the first fix when stop is set.
func killed(t *testing.T, opt Options, stop bool) int {
	t.Helper()
	h := startHelper(t)
	if stop {
		h.start(job{Claude: opt.ClaudeDir, Reports: opt.ReportsDir, Stop: true})
		if r := h.reply(); r != "stopped" {
			t.Fatal(r)
		}
	}
	if err := h.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	h.cmd.Wait()
	return h.cmd.Process.Pid
}

func dotfiles(t *testing.T, dir string) []string {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, ".*"))
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestTheNextCommandClearsUpAfterAKilledOne(t *testing.T) {
	opt, claude, _ := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	put(t, md, "# Mine\n", 0o600)
	killed(t, opt, true)
	if left := dotfiles(t, claude); len(left) != 2 {
		t.Fatalf("the killed command left %v", left)
	}
	if _, err := Apply(threeFixes[:1], opt); err != nil || len(dotfiles(t, claude)) != 2 {
		t.Errorf("a dry run cleared up: %v", err)
	}
	opt.Write = true
	if _, err := Apply(threeFixes[:1], opt); err != nil || len(dotfiles(t, claude)) != 0 {
		t.Errorf("%v, left %v", err, dotfiles(t, claude))
	}
	if got := get(t, md); !strings.HasPrefix(got, "# Mine\n") || !strings.Contains(got, threeFixes[0].Change) {
		t.Errorf("the file holds %q", got)
	}
}

// Only what this tool left goes, only when its process is gone, and a second
// name with an edit that is nowhere else stays.
func TestWhatIsLeftOver(t *testing.T) {
	for name, run := range map[string]func(opt Options) error{
		"apply":  func(opt Options) error { _, err := Apply(threeFixes[1:2], opt); return err },
		"revert": func(opt Options) error { _, err := Revert(threeFixes[0].ID, opt); return err },
		"reword": func(opt Options) error { _, err := Reword(threeFixes[0].ID, "- New words.", opt); return err },
	} {
		t.Run(name, func(t *testing.T) {
			opt, claude, _ := dirs(t)
			opt.Write = true
			md := filepath.Join(claude, "CLAUDE.md")
			put(t, md, "# Mine\n", 0o600)
			applyAll(t, opt, threeFixes[0])
			dead, alive := killed(t, opt, false), os.Getpid()
			goes := map[string]string{
				fmt.Sprintf(".CLAUDE.md.tmp%d-12", dead): "half",
				// The file from before the apply, which is in backups.
				fmt.Sprintf(".CLAUDE.md.old%d", dead): "# Mine\n",
			}
			stays := map[string]string{
				fmt.Sprintf(".CLAUDE.md.tmp%d-12", alive):     "half",
				fmt.Sprintf(".CLAUDE.md.tmp%d", dead):         "no number after it",
				fmt.Sprintf(".CLAUDE.md.old%d-12", dead):      "a number after it",
				fmt.Sprintf(".CLAUDE.md.old%d.bak", dead):     "# Mine\n",
				fmt.Sprintf(".CLAUDE.md.old0%d", dead):        "# Mine\n",
				fmt.Sprintf(".CLAUDE.md.keep.tmp%d-12", dead): "mine",
				fmt.Sprintf(".settings.json.tmp%d-12", dead):  "another file's",
				fmt.Sprintf("CLAUDE.md.old%d", dead):          "# Mine\n",
				".CLAUDE.md.old":                              "# Mine\n",
				".CLAUDE.md.tmp99999999999999999999-1":        "no process ID",
			}
			for _, files := range []map[string]string{goes, stays} {
				for file, s := range files {
					put(t, filepath.Join(claude, file), s, 0o600)
				}
			}
			link := filepath.Join(claude, fmt.Sprintf(".CLAUDE.md.tmp%d-34", dead))
			if err := os.Symlink(md, link); err != nil {
				t.Fatal(err)
			}
			if err := run(opt); err != nil {
				t.Fatal(err)
			}
			for file := range goes {
				if _, err := os.Lstat(filepath.Join(claude, file)); !os.IsNotExist(err) {
					t.Errorf("%s is left: %v", file, err)
				}
			}
			for file, s := range stays {
				if b, err := os.ReadFile(filepath.Join(claude, file)); err != nil || string(b) != s {
					t.Errorf("%s: %q, %v", file, b, err)
				}
			}
			if _, err := os.Lstat(link); err != nil {
				t.Errorf("the symlink: %v", err)
			}
			edit := filepath.Join(claude, fmt.Sprintf(".CLAUDE.md.old%d", dead))
			put(t, edit, "# Mine\nan edit that is nowhere else\n", 0o600)
			if _, err := Apply(threeFixes[2:], opt); err != nil || !strings.Contains(get(t, edit), "nowhere else") {
				t.Errorf("%v", err)
			}
			// Once the edit is in the file, it is.
			put(t, md, get(t, edit), 0o600)
			if _, err := Apply(threeFixes[2:], opt); err != nil {
				t.Error(err)
			}
			if _, err := os.Lstat(edit); !os.IsNotExist(err) {
				t.Errorf("the second name of an edit that is in the file is left: %v", err)
			}
		})
	}
}

// Without the size from before, an append that fails could be cut to nothing.
func TestARecordFileThatCannotBeLookedAt(t *testing.T) {
	reports := t.TempDir()
	if err := os.Mkdir(filepath.Join(reports, "coach"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(appliedFile, filepath.Join(reports, "coach", appliedFile)); err != nil {
		t.Fatal(err)
	}
	if err := appendRecord(reports, appliedFile, Record{ID: "aaaaaaaaaaaa"}); !errors.Is(err, syscall.ELOOP) {
		t.Errorf("%v", err)
	}
}

// Without a reports directory the lock would be made in the working directory.
func TestNoLockWithoutAReportsDirectory(t *testing.T) {
	here := t.TempDir()
	t.Chdir(here)
	opt := Options{ClaudeDir: t.TempDir(), Write: true}
	for name, run := range map[string]func() error{
		"revert":  func() error { _, err := Revert(threeFixes[0].ID, opt); return err },
		"reword":  func() error { _, err := Reword(threeFixes[0].ID, "- New words.", opt); return err },
		"accept":  func() error { _, err := Accept(threeFixes[0].ID, opt); return err },
		"untrack": func() error { _, err := Untrack(threeFixes[0].ID, opt); return err },
	} {
		if err := run(); err == nil || err.Error() != "reports directory is empty" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if left, err := os.ReadDir(here); err != nil || len(left) != 0 {
		t.Errorf("made %v, %v", left, err)
	}
}

func TestTheLockIsNoSymlink(t *testing.T) {
	opt, claude, reports := dirs(t)
	opt.Write = true
	if err := os.Mkdir(filepath.Join(reports, "coach"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(claude, "elsewhere"), filepath.Join(reports, "coach", lockFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(threeFixes, opt); err == nil || !strings.Contains(err.Error(), "is now a symlink") {
		t.Errorf("%v", err)
	}
	if left := tree(t, claude); len(left) != 1 {
		t.Errorf("made %v", left)
	}
}

// alone says whether this process runs the test and nothing else. When not, it
// has one do that: a limit on files would hit the test log of go test too.
func alone(t *testing.T) bool {
	t.Helper()
	if os.Getenv("COACH_TEST_ALONE") != "" {
		return true
	}
	cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "COACH_TEST_ALONE=1")
	if out, err := cmd.CombinedOutput(); err != nil || strings.Count(string(out), "--- PASS: "+t.Name()+"/") != len(writers) {
		t.Errorf("%v\n%s", err, out)
	}
	return false
}

// limited runs f while no file may grow past size.
func limited(t *testing.T, size int, f func()) {
	t.Helper()
	var was syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was); err != nil {
		t.Fatal(err)
	}
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: uint64(size), Max: was.Max}); err != nil {
		t.Fatal(err)
	}
	defer syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was)
	f()
}

// On a full disk half a copy is written. Nothing changes then, and the half is
// taken away, as is the whole copy made before it.
func TestNoChangeWhenACopyIsCutShort(t *testing.T) {
	if !alone(t) {
		return
	}
	forEachWriter(t, func(t *testing.T, w writer) {
		cur, _ := os.ReadFile(w.target)
		size := len(cur) + 1
		if strings.Contains(t.Name(), "revert") {
			size = len(cur) - 1
		}
		claude, reports := tree(t, w.opt.ClaudeDir), copiesIn(t, w.opt.ReportsDir)
		var err error
		limited(t, size, func() { err = w.run() })
		if !errors.Is(err, syscall.EFBIG) || !strings.Contains(err.Error(), "backups") {
			t.Fatalf("%v", err)
		}
		if !reflect.DeepEqual(tree(t, w.opt.ClaudeDir), claude) || !reflect.DeepEqual(copiesIn(t, w.opt.ReportsDir), reports) {
			t.Error("the refusal wrote")
		}
	})
}

// On a full disk half a line is written, and applied.jsonl could not be read.
func TestARecordCutShortIsTakenBack(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS does not hold an append to the limit on file size")
	}
	if !alone(t) {
		return
	}
	forEachWriter(t, func(t *testing.T, w writer) {
		if err := appendRecord(w.opt.ReportsDir, appliedFile, Record{Action: ActionReverted, ID: "ffffffffffff", Title: strings.Repeat("long ", 2000)}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(w.opt.ReportsDir, "coach", appliedFile)
		was := get(t, path)
		var err error
		limited(t, len(was)+10, func() { err = w.run() })
		if !errors.Is(err, syscall.EFBIG) || !errors.Is(err, errUnrecorded) {
			t.Fatalf("%v", err)
		}
		if get(t, path) != was {
			t.Error("applied.jsonl is not as it was")
		}
		if err := w.run(); err != nil {
			t.Errorf("with room again: %v", err)
		}
	})
}
