package coach

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// applyAll applies each fix with --write, a minute apart.
func applyAll(t *testing.T, opt Options, ps ...Proposal) {
	t.Helper()
	opt.Write = true
	for _, p := range ps {
		if _, err := Apply([]Proposal{p}, opt); err != nil {
			t.Fatal(err)
		}
		opt.Now = opt.Now.Add(time.Minute)
	}
}

// markdown is p's block as apply writes it on applyNow's day.
func markdown(p Proposal) string {
	return "<!-- weekly-insights:" + p.ID + " 2026-11-30 -->\n" + p.Change + "\n"
}

func ownLines(s string) []string {
	return slices.DeleteFunc(strings.Split(s, "\n"), func(l string) bool { return l == "" })
}

var threeFixes = []Proposal{mdProposal("- First."), mdProposal("- Second.\n- It goes on.\n- It ends here."), mdProposal("- Third.")}

// Every order of taking three fixes back leaves the others whole and, at the
// end, the user's own text alone.
func TestRevertAnyOrder(t *testing.T) {
	for _, order := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		for name, own := range map[string]string{
			"one final newline":  "# Mine\n\n- keep this\n",
			"no final newline":   "# Mine\n\n- keep this",
			"two final newlines": "# Mine\n\n- keep this\n\n",
		} {
			for _, added := range []string{"", "- added later\n"} {
				t.Run(fmt.Sprint(order, name, added != ""), func(t *testing.T) {
					opt, claude, reports := dirs(t)
					md := filepath.Join(claude, "CLAUDE.md")
					put(t, md, own, 0o640)
					applyAll(t, opt, threeFixes...)
					put(t, md, added+get(t, md), 0o640)
					opt.Write = true
					for n, i := range order {
						if _, err := Revert(threeFixes[i].ID, opt); err != nil {
							t.Fatal(err)
						}
						recs, _ := Records(reports)
						for j, rec := range recs[:3] {
							gone := slices.Contains(order[:n+1], j)
							if ok, why := StillPresent(rec, Files{ClaudeMD: get(t, md)}); ok == gone {
								t.Fatalf("after %v fix %d present %t (%s):\n%s", order[:n+1], j, ok, why, get(t, md))
							}
						}
					}
					got, want := get(t, md), added+own
					if !slices.Equal(ownLines(got), ownLines(want)) || len(want)-len(got) > 1 || len(got)-len(want) > 1 {
						t.Fatalf("left %q, want %q", got, want)
					}
				})
			}
		}
	}
}

// The user's own text above the section, between two fixes and under a later
// heading keeps its bytes, and the heading stays while anything is under it.
func TestRevertKeepsOwnText(t *testing.T) {
	opt, claude, _ := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	put(t, md, "# Mine\n\n- keep this\n", 0o600)
	applyAll(t, opt, threeFixes...)
	a, b, c := markdown(threeFixes[0]), markdown(threeFixes[1]), markdown(threeFixes[2])
	top, later := "added\t \n# Mine\n\n- keep this\n\n"+ManagedHeading+"\n", "\n## Later\r\n\n\n- theirs"
	put(t, md, top+"\n"+a+"\nmine, between\n\n"+b+"\n"+c+later, 0o600)
	opt.Write = true
	for _, step := range []struct {
		fix  Proposal
		want string
	}{
		{threeFixes[0], top + "\nmine, between\n\n" + b + "\n" + c + later},
		{threeFixes[1], top + "\nmine, between\n\n" + c + later},
		{threeFixes[2], top + "\nmine, between\n" + later},
	} {
		if _, err := Revert(step.fix.ID, opt); err != nil || get(t, md) != step.want {
			t.Fatalf("%v, got\n%q\nwant\n%q", err, get(t, md), step.want)
		}
	}
}

func TestRevertHeadingGoesOnlyWhenEmpty(t *testing.T) {
	p := threeFixes[0]
	block := markdown(p)
	for name, c := range map[string]struct{ file, want string }{
		"before a later heading":     {"x\n\n" + ManagedHeading + "\n\n" + block + "\n## Later\n", "x\n\n## Later\n"},
		"text under a deeper one":    {"x\n\n" + ManagedHeading + "\n\n" + block + "\n### Mine\n", "x\n\n" + ManagedHeading + "\n\n### Mine\n"},
		"text above the block":       {"x\n\n" + ManagedHeading + "\n\nmine\n\n" + block, "x\n\n" + ManagedHeading + "\n\nmine\n"},
		"block moved elsewhere":      {ManagedHeading + "\n\n## Later\n\n" + block, ManagedHeading + "\n\n## Later\n"},
		"no blank line above either": {"x\n" + ManagedHeading + "\n" + block + "\ny\n", "x\n" + ManagedHeading + "\n\ny\n"},
		"a heading right under it":   {"x\n\n" + ManagedHeading + "\n\n" + block + "## Mine\n", "x\n## Mine\n"},
		"another fix right under it": {"x\n\n" + ManagedHeading + "\n\n" + block + markdown(threeFixes[1]), "x\n\n" + ManagedHeading + "\n" + markdown(threeFixes[1])},
		"final newline taken off":    {"x\n\n" + ManagedHeading + "\n\n" + strings.TrimSuffix(block, "\n"), "x\n"},
	} {
		t.Run(name, func(t *testing.T) {
			opt, claude, _ := dirs(t)
			md := filepath.Join(claude, "CLAUDE.md")
			applyAll(t, opt, p)
			put(t, md, c.file, 0o600)
			opt.Write = true
			if _, err := Revert(p.ID, opt); err != nil || get(t, md) != c.want {
				t.Fatalf("%v, got %q, want %q", err, get(t, md), c.want)
			}
		})
	}
}

// Only an empty line above the block or its heading is dropped, the kind
// apply adds. One that holds spaces or a carriage return is the user's own.
func TestRevertDropsOnlyAnEmptyLineAbove(t *testing.T) {
	p := threeFixes[0]
	for name, c := range map[string]struct{ above, left string }{
		"empty":           {"mine\n\n", "mine\n"},
		"two empty":       {"mine\n\n\n", "mine\n\n"},
		"spaces":          {"mine\n  \n", "mine\n  \n"},
		"tab":             {"mine\n\t\n", "mine\n\t\n"},
		"carriage return": {"mine\r\n\r\n", "mine\r\n\r\n"},
	} {
		for under, heading := range map[string]string{"block": "", "heading": ManagedHeading + "\n\n"} {
			t.Run(name+" above the "+under, func(t *testing.T) {
				opt, claude, _ := dirs(t)
				md := filepath.Join(claude, "CLAUDE.md")
				applyAll(t, opt, p)
				put(t, md, c.above+heading+markdown(p), 0o600)
				opt.Write = true
				if _, err := Revert(p.ID, opt); err != nil || get(t, md) != c.left {
					t.Fatalf("%v, left %q, want %q", err, get(t, md), c.left)
				}
			})
		}
	}
}

// A file apply created is kept, empty, once anything else had changed in it.
func TestRevertBlockNeverDeletes(t *testing.T) {
	opt, claude, _ := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	applyAll(t, opt, threeFixes[0], threeFixes[2])
	opt.Write = true
	for _, p := range []Proposal{threeFixes[2], threeFixes[0]} {
		if p.ID == threeFixes[0].ID {
			put(t, md, "\n"+get(t, md), 0o600)
		}
		if _, err := Revert(p.ID, opt); err != nil {
			t.Fatal(err)
		}
	}
	if got := get(t, md); strings.TrimSpace(got) != "" {
		t.Fatalf("left %q", got)
	}
}

func TestRevertBlockDryRunBackupAndRecord(t *testing.T) {
	opt, claude, reports := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	put(t, md, "# Mine\n", 0o640)
	p := threeFixes[1]
	applyAll(t, opt, p)
	applied, _ := Records(reports)
	edited := "added\n" + get(t, md)
	put(t, md, edited, 0o640)
	before := []map[string]string{tree(t, claude), tree(t, reports)}
	o, err := Revert(p.ID, opt)
	if err != nil || !o.BlockOnly || o.Backup != "" || o.SHA256 != "" || !strings.Contains(o.Diff, "\n-- It ends here.\n") || strings.Contains(o.Diff, "-added") {
		t.Fatalf("dry run %+v, %v", o, err)
	}
	if after := []map[string]string{tree(t, claude), tree(t, reports)}; !reflect.DeepEqual(before, after) {
		t.Fatal("a dry run changed the trees")
	}
	// The same second as the apply, whose own backup must survive.
	opt.Write = true
	w, err := Revert(p.ID, opt)
	if err != nil || w.Diff != o.Diff || get(t, md) != "added\n# Mine\n" {
		t.Fatalf("%+v, %v, left %q", w, err, get(t, md))
	}
	if fi, _ := os.Stat(md); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640 kept", fi.Mode().Perm())
	}
	if get(t, applied[0].Backup) != "# Mine\n" {
		t.Errorf("the backup of the apply now holds %q", get(t, applied[0].Backup))
	}
	if filepath.Dir(w.Backup) != filepath.Join(reports, "coach", "backups", "20261130T091500Z", p.ID) || get(t, w.Backup) != edited {
		t.Errorf("backup %s", w.Backup)
	}
	if fi, _ := os.Stat(w.Backup); fi.Mode().Perm() != 0o600 {
		t.Errorf("backup mode %v", fi.Mode().Perm())
	}
	recs, _ := Records(reports)
	want := Record{Action: ActionReverted, ID: p.ID, Rule: p.Rule, Target: md, RevertedAt: &applyNow, Label: "2026-11-29",
		Backup: w.Backup, SHA256: hashHex([]byte("added\n# Mine\n"))}
	if len(recs) != 2 || !reflect.DeepEqual(recs[1], want) || w.SHA256 != want.SHA256 {
		t.Errorf("records %+v", recs)
	}
}

// refused reverts id and fails unless the error holds each want and neither
// directory changed.
func refused(t *testing.T, id string, opt Options, want ...string) {
	t.Helper()
	opt.Write = true
	before := []map[string]string{tree(t, opt.ClaudeDir), tree(t, opt.ReportsDir)}
	_, err := Revert(id, opt)
	for _, w := range want {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Fatalf("err %v, want %q", err, w)
		}
	}
	if after := []map[string]string{tree(t, opt.ClaudeDir), tree(t, opt.ReportsDir)}; !reflect.DeepEqual(before, after) {
		t.Fatal("a refused revert wrote")
	}
}

func TestRevertRefusesAnotherBlock(t *testing.T) {
	p := threeFixes[1]
	block := markdown(p)
	comment, _, _ := strings.Cut(block, "\n")
	for name, c := range map[string]struct{ old, new, want string }{
		"reworded":                {"- Second.", "- Second, reworded.", "+- Second, reworded."},
		"a line gone":             {"- It ends here.\n", "", "-- It ends here."},
		"a line inside":           {"- It goes", "- mine\n- It goes", "+- mine"},
		"a line under":            {block, block + "  and mine\n", "+  and mine"},
		"a note in the comment":   {comment, comment + " mine", "+" + comment + " mine"},
		"text before the comment": {comment, "mine " + comment, "+mine " + comment},
		"comment missing":         {comment + "\n", "", "-" + comment},
		"block twice":             {block, block + "\n" + block, "+" + comment},
		"comment twice":           {block, comment + "\n\n" + block, "+" + comment},
		"windows line ends":       {block, strings.ReplaceAll(block, "\n", "\r\n"), "- Second.\r"},
	} {
		t.Run(name, func(t *testing.T) {
			opt, claude, _ := dirs(t)
			md := filepath.Join(claude, "CLAUDE.md")
			put(t, md, "# Mine\n", 0o600)
			applyAll(t, opt, p, threeFixes[2])
			put(t, md, strings.Replace(get(t, md), c.old, c.new, 1), 0o600)
			refused(t, p.ID, opt, "changed after it was applied", c.want)
		})
	}
}

func TestRevertRefusesMissingFileAndSymlink(t *testing.T) {
	opt, claude, _ := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	p := threeFixes[0]
	applyAll(t, opt, p)
	content := get(t, md)
	os.Remove(md)
	refused(t, p.ID, opt, "changed after it was applied", "-- First.")
	elsewhere := filepath.Join(claude, "elsewhere.md")
	put(t, elsewhere, "added\n"+content, 0o600)
	if err := os.Symlink(elsewhere, md); err != nil {
		t.Fatal(err)
	}
	refused(t, p.ID, opt, md+" is now a symlink")
	put(t, elsewhere, content, 0o600)
	if _, err := Revert(p.ID, opt); err == nil || !strings.Contains(err.Error(), "is now a symlink") {
		t.Errorf("dry run on an unchanged file: %v", err)
	}
}

func TestRevertRefusesOldRecord(t *testing.T) {
	for name, old := range map[string]func(*Record){
		"no text": func(r *Record) { r.Change = "" },
		"no time": func(r *Record) { r.AppliedAt = nil },
	} {
		t.Run(name, func(t *testing.T) {
			opt, claude, reports := dirs(t)
			md := filepath.Join(claude, "CLAUDE.md")
			p := threeFixes[0]
			applyAll(t, opt, p)
			recs, _ := Records(reports)
			old(&recs[0])
			b, _ := json.Marshal(recs[0])
			put(t, filepath.Join(reports, "coach", "applied.jsonl"), string(b)+"\n", 0o600)
			put(t, md, "added\n"+get(t, md), 0o600)
			refused(t, p.ID, opt, "changed after it was applied", "too old", "+added")
		})
	}
}

// A model-drafted fix has its own comment, and is taken out like the others.
func TestRevertDraftedBlock(t *testing.T) {
	opt, claude, _ := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	p := Proposal{Rule: RuleDrafted, Source: SourceModel, Title: "Drafted", Target: TargetClaudeMD, Change: "- Drafted line.",
		Metric: &Metric{Kind: MetricFriction, Key: "slow"}}
	p.ID = idOf(p)
	applyAll(t, opt, p, threeFixes[0])
	opt.Write = true
	if _, err := Revert(p.ID, opt); err != nil || get(t, md) != ManagedHeading+"\n\n"+markdown(threeFixes[0]) {
		t.Fatalf("%v, left %q", err, get(t, md))
	}
}

func TestRevertOlderAllowRule(t *testing.T) {
	opt, claude, _ := dirs(t)
	path := filepath.Join(claude, "settings.json")
	put(t, path, settingsFixture, 0o640)
	applyAll(t, opt, allowProposal("Bash(ls:*)"), allowProposal("Bash(cat:*)"))
	// An entry of the user's own, and an array on one line that a re-encode
	// would spread out.
	edited := strings.Replace(get(t, path), `"Bash(cat:*)"`, `"Bash(cat:*)",`+"\n      "+`"Bash(mine:*)"`, 1)
	edited = strings.Replace(edited, `"deny": []`, `"deny": ["Bash(a)",  "Bash(b)"]`, 1)
	put(t, path, edited, 0o640)
	opt.Write = true
	o, err := Revert(allowProposal("Bash(ls:*)").ID, opt)
	if want := strings.Replace(edited, "      "+`"Bash(ls:*)",`+"\n", "", 1); err != nil || get(t, path) != want || !o.BlockOnly {
		t.Fatalf("%v, got\n%s\nwant\n%s", err, get(t, path), want)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640 kept", fi.Mode().Perm())
	}
}

func TestRemoveAllow(t *testing.T) {
	for in, want := range map[string]string{
		"{\"permissions\": {\"allow\": [\n  \"R\"\n]}}":         `{"permissions": {"allow": []}}`,
		`{"permissions":{"allow":["R","a"]}}` + "\n":            `{"permissions":{"allow":["a"]}}` + "\n",
		`{"permissions":{"allow":["a" , "R" ]}}`:                `{"permissions":{"allow":["a"  ]}}`,
		`{"permissions":{"allow":["a,","R"]},"x":"R","n":1.50}`: `{"permissions":{"allow":["a,"]},"x":"R","n":1.50}`,
		`{"permissions":{"deny":["R"],"allow":[{},"R",["R"]]}}`: `{"permissions":{"deny":["R"],"allow":[{},["R"]]}}`,
	} {
		if got, err := removeAllow([]byte(in), "R"); err != nil || string(got) != want {
			t.Errorf("%s: got %q, want %q (%v)", in, got, want, err)
		}
	}
}

func TestRevertRefusesAllowRule(t *testing.T) {
	p := allowProposal("Bash(ls:*)")
	for file, want := range map[string]string{
		`{"permissions": {"allow": [}`:                                                         "not valid JSON",
		`{"permissions": {"allow": {"a": "Bash(ls:*)"}}}`:                                      "not an array",
		`{"permissions": {"allow": ["Bash(ls -a)"]}}`:                                          "lists Bash(ls:*) 0 times",
		`{"permissions": {"allow": ["Bash(ls:*)", "Bash(ls:*)"]}}`:                             "lists Bash(ls:*) 2 times",
		`{"permissions": {"allow": ["Bash(ls:*)"], "allow": ["Bash(ls:*)"]}}`:                  "lists Bash(ls:*) 2 times",
		`{"permissions": {"allow": ["Bash(ls:*)"]}, "permissions": {"allow": ["Bash(ls:*)"]}}`: "lists Bash(ls:*) 2 times",
	} {
		opt, claude, _ := dirs(t)
		applyAll(t, opt, p)
		put(t, filepath.Join(claude, "settings.json"), file, 0o600)
		refused(t, p.ID, opt, "changed after it was applied", want)
	}
}

func TestProjectRevertBlock(t *testing.T) {
	f := newProjectFix(t)
	md, global := filepath.Join(f.dir, "CLAUDE.md"), filepath.Join(f.claude, "CLAUDE.md")
	own := get(t, md)
	second := fixFor(f.dir, "- Second.")
	applyAll(t, f.opt, f.fix(), second)
	f.opt.Write = true
	if o, err := Revert(f.fix().ID, f.opt); err != nil || !o.BlockOnly {
		t.Fatalf("%+v, %v", o, err)
	}
	if want := own + "\n" + ManagedHeading + "\n\n" + markdown(second); get(t, md) != want {
		t.Errorf("got\n%s\nwant\n%s", get(t, md), want)
	}
	if get(t, global) != "# Global\n" {
		t.Error("the global CLAUDE.md changed")
	}
	if recs, _ := ProjectRecords(f.reports, f.dir); len(recs) != 3 || recs[2].Action != ActionReverted || recs[2].Project != f.dir {
		t.Errorf("records %+v", recs)
	}
}
