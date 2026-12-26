package coach

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writer is a command that writes the target, ready to run.
type writer struct {
	opt    Options
	target string
	run    func() error
}

// writers is every kind of write to a file a person may be editing.
var writers = map[string]func(t *testing.T) writer{
	"apply": func(t *testing.T) writer {
		opt, claude, _ := dirs(t)
		opt.Write = true
		md := filepath.Join(claude, "CLAUDE.md")
		put(t, md, "# Mine\n", 0o640)
		return writer{opt, md, func() error { _, err := Apply([]Proposal{threeFixes[0]}, opt); return err }}
	},
	"apply creates the file": func(t *testing.T) writer {
		opt, claude, _ := dirs(t)
		opt.Write = true
		return writer{opt, filepath.Join(claude, "CLAUDE.md"), func() error { _, err := Apply([]Proposal{threeFixes[0]}, opt); return err }}
	},
	"apply an allow rule": func(t *testing.T) writer {
		opt, claude, _ := dirs(t)
		opt.Write = true
		settings := filepath.Join(claude, "settings.json")
		put(t, settings, "{}\n", 0o600)
		return writer{opt, settings, func() error { _, err := Apply([]Proposal{allowProposal("Bash(git status:*)")}, opt); return err }}
	},
	"revert to the backup": func(t *testing.T) writer {
		opt, claude, _ := dirs(t)
		opt.Write = true
		md := filepath.Join(claude, "CLAUDE.md")
		put(t, md, "# Mine\n", 0o640)
		applyAll(t, opt, threeFixes[0])
		return writer{opt, md, func() error { _, err := Revert(threeFixes[0].ID, opt); return err }}
	},
	"revert removes the file": func(t *testing.T) writer {
		opt, claude, _ := dirs(t)
		opt.Write = true
		applyAll(t, opt, threeFixes[0])
		return writer{opt, filepath.Join(claude, "CLAUDE.md"), func() error { _, err := Revert(threeFixes[0].ID, opt); return err }}
	},
	"revert one fix": func(t *testing.T) writer {
		opt, claude, _ := dirs(t)
		opt.Write = true
		applyAll(t, opt, threeFixes[0], threeFixes[1])
		return writer{opt, filepath.Join(claude, "CLAUDE.md"), func() error { _, err := Revert(threeFixes[0].ID, opt); return err }}
	},
	"reword": func(t *testing.T) writer {
		opt, claude, _ := dirs(t)
		opt.Write = true
		applyAll(t, opt, threeFixes[0])
		return writer{opt, filepath.Join(claude, "CLAUDE.md"), func() error { _, err := Reword(threeFixes[0].ID, "- New words.", opt); return err }}
	},
}

func forEachWriter(t *testing.T, test func(t *testing.T, w writer)) {
	for name, start := range writers {
		t.Run(name, func(t *testing.T) {
			defer func() { beforeWrite = func() {} }()
			w := start(t)
			test(t, w)
		})
	}
}

// An edit that lands after the file was read, 1,000 times for each kind of
// write, is there afterwards, and the refusal leaves nothing behind.
func TestAnEditMadeMeanwhileIsKept(t *testing.T) {
	forEachWriter(t, func(t *testing.T, w writer) {
		claude, reports := w.opt.ClaudeDir, w.opt.ReportsDir
		was, err := os.ReadFile(w.target)
		there := err == nil
		before := tree(t, reports)
		for i := range 1000 {
			late, want := fmt.Sprintf("%slate %d\n", was, i), ""
			landed := 0
			beforeWrite = func() {
				landed++
				var err error
				switch {
				case i%3 == 0:
					want, err = late, os.WriteFile(w.target, []byte(late), 0o600)
				case i%3 == 1 || !there:
					// As an editor that saves a new file over the old one.
					if err = os.WriteFile(w.target+"~", []byte(late), 0o600); err == nil {
						want, err = late, os.Rename(w.target+"~", w.target)
					}
				default:
					err = os.Remove(w.target)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := w.run(); err == nil || !strings.HasSuffix(err.Error(), w.target+" changed while this ran; run it again") {
				t.Fatalf("%d: %v", i, err)
			}
			got, _ := os.ReadFile(w.target)
			if landed != 1 || string(got) != want {
				t.Fatalf("%d: landed %d, the file holds %q, want %q", i, landed, got, want)
			}
			if names, _ := filepath.Glob(filepath.Join(claude, ".*")); len(names) != 0 {
				t.Fatalf("%d: left %q", i, names)
			}
			if !reflect.DeepEqual(tree(t, reports), before) {
				t.Fatalf("%d: the refusal wrote to the reports directory", i)
			}
			if there {
				put(t, w.target, string(was), 0o600)
			} else if err := os.Remove(w.target); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// An empty file is not the same as none.
func TestAFileMadeMeanwhileIsKept(t *testing.T) {
	defer func() { beforeWrite = func() {} }()
	w := writers["apply creates the file"](t)
	beforeWrite = func() { put(t, w.target, "", 0o644) }
	if err := w.run(); err == nil || get(t, w.target) != "" {
		t.Errorf("%v, the file holds %q", err, get(t, w.target))
	}
}

// blockRecords makes the next append to applied.jsonl fail.
func blockRecords(t *testing.T, reports string) {
	t.Helper()
	path := filepath.Join(reports, "coach", "applied.jsonl")
	os.Rename(path, path+".moved")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestAnUnrecordedChangeIsPutBack(t *testing.T) {
	forEachWriter(t, func(t *testing.T, w writer) {
		before := tree(t, w.opt.ClaudeDir)
		calls := 0
		beforeWrite = func() {
			if calls++; calls == 1 {
				blockRecords(t, w.opt.ReportsDir)
			}
		}
		copies := copiesIn(t, w.opt.ReportsDir)
		err := w.run()
		if err == nil || !strings.Contains(err.Error(), "could not be recorded") || !strings.HasSuffix(err.Error(), w.target+" was put back as it was") {
			t.Fatalf("%v", err)
		}
		if after := tree(t, w.opt.ClaudeDir); !reflect.DeepEqual(after, before) {
			t.Errorf("the file is not as it was:\n%v\nbefore:\n%v", after, before)
		}
		if after := copiesIn(t, w.opt.ReportsDir); !reflect.DeepEqual(after, copies) {
			t.Errorf("copies %v, before %v", after, copies)
		}
	})
}

// A file that changed again since is not put back, and the error names the copy.
func TestAnUnrecordedChangeKeepsALaterEdit(t *testing.T) {
	forEachWriter(t, func(t *testing.T, w writer) {
		was, err := os.ReadFile(w.target)
		there := err == nil
		calls := 0
		beforeWrite = func() {
			switch calls++; calls {
			case 1:
				blockRecords(t, w.opt.ReportsDir)
			case 2:
				put(t, w.target, "later\n", 0o600)
			}
		}
		err = w.run()
		if err == nil || !strings.Contains(err.Error(), "could not be recorded") || strings.Contains(err.Error(), "refusing") {
			t.Fatalf("%v", err)
		}
		if got := get(t, w.target); got != "later\n" {
			t.Errorf("the file holds %q", got)
		}
		_, path, named := strings.Cut(err.Error(), "a copy from before the change is ")
		switch {
		case !there && !strings.HasSuffix(err.Error(), "it was not there before the change"):
			t.Errorf("%v", err)
		case there && (!named || get(t, path) != string(was)):
			t.Errorf("no copy of the file from before: %v", err)
		}
	})
}

// copiesIn is what is under backups.
func copiesIn(t *testing.T, reports string) map[string]string {
	t.Helper()
	dir := filepath.Join(reports, "coach", "backups")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	return tree(t, dir)
}

func TestAcceptRefusesALateEdit(t *testing.T) {
	defer func() { beforeWrite = func() {} }()
	opt, claude, reports := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	applyAll(t, opt, threeFixes[0])
	put(t, md, strings.Replace(get(t, md), threeFixes[0].Change, "- By hand.", 1), 0o600)
	opt.Write = true
	before := tree(t, reports)
	beforeWrite = func() { put(t, md, get(t, md)+"- And more.\n", 0o600) }
	if _, err := Accept(threeFixes[0].ID, opt); err == nil || !strings.HasSuffix(err.Error(), "changed while this ran; run it again") {
		t.Fatalf("%v", err)
	}
	if !reflect.DeepEqual(tree(t, reports), before) {
		t.Error("the refusal wrote")
	}
}
