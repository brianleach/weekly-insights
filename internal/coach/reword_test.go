package coach

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/snapshot"
)

var rewordNow = applyNow.AddDate(0, 0, 18)

const threeLines = "- New words.\n- They go on.\n- They end here."

// rewordedMarkdown is p's block after a rewording on rewordNow's day.
func rewordedMarkdown(p Proposal, text string) string {
	return "<!-- weekly-insights:" + p.ID + " 2026-11-30 reworded 2026-12-18 -->\n" + text + "\n"
}

// Each of three fixes takes new words, shorter or longer, and every other byte
// of the file stays, the user's own line ends and a missing final newline too.
func TestRewordChangesOnlyItsBlock(t *testing.T) {
	for i, p := range threeFixes {
		for _, text := range []string{"- One line.", threeLines} {
			for name, own := range map[string]string{
				"plain":            "# Mine\n\n- keep this\n",
				"windows":          "# Mine\r\n\r\n- keep this\t \r\n",
				"no final newline": "# Mine\n",
			} {
				t.Run(fmt.Sprint(i, len(text), name), func(t *testing.T) {
					opt, claude, reports := dirs(t)
					md := filepath.Join(claude, "CLAUDE.md")
					put(t, md, own, 0o640)
					applyAll(t, opt, threeFixes...)
					before := get(t, md) + "\n## Later\n\n- theirs"
					if name == "no final newline" {
						before = strings.TrimSuffix(get(t, md), "\n")
					}
					put(t, md, before, 0o640)
					want := strings.TrimSuffix(strings.Replace(before+"\n", markdown(p), rewordedMarkdown(p, text), 1), "\n")

					opt.Now = rewordNow
					trees := []map[string]string{tree(t, claude), tree(t, reports)}
					dry, err := Reword(p.ID, text, opt)
					if err != nil || dry.Diff != unifiedDiff("a/CLAUDE.md", "b/CLAUDE.md", []byte(before), []byte(want)) || dry.Backup != "" {
						t.Fatalf("dry run %+v, %v", dry, err)
					}
					if !reflect.DeepEqual(trees, []map[string]string{tree(t, claude), tree(t, reports)}) {
						t.Fatal("a dry run changed the trees")
					}
					opt.Write = true
					o, err := Reword(p.ID, text, opt)
					if err != nil || o.Diff != dry.Diff || get(t, md) != want {
						t.Fatalf("%v, got\n%q\nwant\n%q", err, get(t, md), want)
					}
					if fi, _ := os.Stat(md); fi.Mode().Perm() != 0o640 {
						t.Errorf("mode %v, want 0640 kept", fi.Mode().Perm())
					}
					if fi, _ := os.Stat(o.Backup); fi.Mode().Perm() != 0o600 || get(t, o.Backup) != before {
						t.Errorf("backup %s, mode %v", o.Backup, fi.Mode().Perm())
					}
					recs, _ := Records(reports)
					rec := recs[i]
					rec.Action, rec.RewordedAt, rec.Change, rec.Original = ActionReworded, &rewordNow, text, p.Change
					rec.Backup, rec.SHA256, rec.AppliedCopy = o.Backup, hashHex([]byte(want)), recs[3].AppliedCopy
					if !reflect.DeepEqual(recs[3], rec) || get(t, rec.AppliedCopy) != want || rec.Baseline == nil {
						t.Errorf("record %+v\nwant %+v", recs[3], rec)
					}
				})
			}
		}
	}
}

// Two rewordings in one second keep both backups, the first words and the day
// of the apply. The revert takes out the last words, never puts older ones
// back, and the fix can be applied again.
func TestRewordTwiceThenRevert(t *testing.T) {
	for _, own := range []string{"# Mine\n", ""} {
		opt, claude, reports := dirs(t)
		md := filepath.Join(claude, "CLAUDE.md")
		if own != "" {
			put(t, md, own, 0o600)
		}
		p := threeFixes[0]
		applyAll(t, opt, p)
		opt.Write, opt.Now = true, rewordNow
		var backups []string
		for _, text := range []string{threeLines, "- Last words."} {
			o, err := Reword(p.ID, text, opt)
			if err != nil {
				t.Fatal(err)
			}
			backups = append(backups, o.Backup)
		}
		if !strings.Contains(get(t, backups[0]), p.Change) || !strings.Contains(get(t, backups[1]), threeLines) {
			t.Errorf("backups %q", backups)
		}
		if !strings.Contains(get(t, md), rewordedMarkdown(p, "- Last words.")) {
			t.Errorf("file %q", get(t, md))
		}
		if recs, _ := Records(reports); recs[2].Original != p.Change || !recs[2].AppliedAt.Equal(applyNow) {
			t.Errorf("record %+v", recs[2])
		}
		o, err := Revert(p.ID, opt)
		if err != nil || !o.BlockOnly || get(t, md) != own {
			t.Fatalf("%v, left %q, want %q", err, get(t, md), own)
		}
		refusedReword(t, p.ID, "- Again.", opt, "already reverted")
		if o, err := Apply([]Proposal{p}, opt); err != nil || o[0].Note != "" {
			t.Fatalf("apply again %+v, %v", o, err)
		}
	}
}

// refusedReword rewords id and fails unless the error holds want and neither
// directory changed.
func refusedReword(t *testing.T, id, text string, opt Options, want string) {
	t.Helper()
	opt.Write = true
	before := []map[string]string{tree(t, opt.ClaudeDir), tree(t, opt.ReportsDir)}
	_, err := Reword(id, text, opt)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err %v, want %q", err, want)
	}
	if edited := strings.Contains(want, "not as applied"); strings.Contains(err.Error(), "changed after it was applied") != edited {
		t.Fatalf("err %v, edited %t", err, edited)
	}
	if !reflect.DeepEqual(before, []map[string]string{tree(t, opt.ClaudeDir), tree(t, opt.ReportsDir)}) {
		t.Fatal("a refused rewording wrote")
	}
}

func TestRewordRefusesText(t *testing.T) {
	opt, claude, _ := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	put(t, md, "# Mine\n\n- Said at the top already.\n", 0o600)
	applyAll(t, opt, threeFixes...)
	put(t, md, get(t, md)+"\n- Said at the end already.\n", 0o600)
	for text, want := range map[string]string{
		"":                                     "the new text is empty",
		" \r\n\t":                              "the new text is empty",
		"- Words.\n## Heading":                 "cannot be used",
		"- Words.\n\n- After a blank.":         "cannot be used",
		"- Words <!-- weekly-insights:abc -->": "cannot be used",
		"- Not UTF-8 \xff here.":               "not valid UTF-8",
		"-  first":                             "says the same",
		"- said at the TOP already":            "already elsewhere",
		"- said at the END already":            "already elsewhere",
		"- Third!":                             "already elsewhere",
	} {
		t.Run(text, func(t *testing.T) { refusedReword(t, threeFixes[0].ID, text, opt, want) })
	}
}

func TestRewordRefusesBlock(t *testing.T) {
	p := threeFixes[1]
	block := markdown(p)
	comment, _, _ := strings.Cut(block, "\n")
	for name, c := range map[string]struct{ old, new string }{
		"edited by hand":    {"- Second.", "- Second, reworded."},
		"a line under":      {block, block + "  and mine\n"},
		"comment missing":   {comment + "\n", ""},
		"comment twice":     {block, comment + "\n\n" + block},
		"windows line ends": {block, strings.ReplaceAll(block, "\n", "\r\n")},
	} {
		t.Run(name, func(t *testing.T) {
			opt, claude, _ := dirs(t)
			md := filepath.Join(claude, "CLAUDE.md")
			applyAll(t, opt, p, threeFixes[2])
			put(t, md, strings.Replace(get(t, md), c.old, c.new, 1), 0o600)
			refusedReword(t, p.ID, "- New words.", opt, "its block is not as applied")
		})
	}
}

func TestRewordRefusesFileAndRecord(t *testing.T) {
	p := threeFixes[0]
	t.Run("symlink", func(t *testing.T) {
		opt, claude, _ := dirs(t)
		md := filepath.Join(claude, "CLAUDE.md")
		applyAll(t, opt, p)
		if err := os.Rename(md, filepath.Join(claude, "elsewhere.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("elsewhere.md", md); err != nil {
			t.Fatal(err)
		}
		refusedReword(t, p.ID, "- New words.", opt, md+" is now a symlink")
	})
	t.Run("missing file", func(t *testing.T) {
		opt, claude, _ := dirs(t)
		applyAll(t, opt, p)
		os.Remove(filepath.Join(claude, "CLAUDE.md"))
		refusedReword(t, p.ID, "- New words.", opt, "no such file")
	})
	t.Run("allow rule", func(t *testing.T) {
		opt, claude, _ := dirs(t)
		put(t, filepath.Join(claude, "settings.json"), settingsFixture, 0o600)
		a := allowProposal("Bash(ls:*)")
		applyAll(t, opt, a)
		refusedReword(t, a.ID, "- New words.", opt, "revert it and apply another")
	})
	t.Run("unknown", func(t *testing.T) {
		opt, _, _ := dirs(t)
		refusedReword(t, p.ID, "- New words.", opt, "no applied record")
	})
	for name, old := range map[string]func(*Record){
		"no text": func(r *Record) { r.Change = "" },
		"no time": func(r *Record) { r.AppliedAt = nil },
	} {
		t.Run(name, func(t *testing.T) {
			opt, _, reports := dirs(t)
			applyAll(t, opt, p)
			recs, _ := Records(reports)
			old(&recs[0])
			b, _ := json.Marshal(recs[0])
			put(t, filepath.Join(reports, "coach", "applied.jsonl"), string(b)+"\n", 0o600)
			refusedReword(t, p.ID, "- New words.", opt, "too old")
		})
	}
}

// The file is read again just before the write: an edit or a link that came in
// since stays as it is, and no backup is left behind.
func TestRewordRefusesALateEdit(t *testing.T) {
	for want, late := range map[string]func(md string) error{
		"changed while this ran": func(md string) error { return os.WriteFile(md, []byte("late\n"), 0o600) },
		"is now a symlink": func(md string) error {
			if err := os.Rename(md, md+".moved"); err != nil {
				return err
			}
			return os.Symlink(md+".moved", md)
		},
	} {
		t.Run(want, func(t *testing.T) {
			opt, claude, reports := dirs(t)
			applyAll(t, opt, threeFixes[0])
			opt.Write, opt.Now = true, rewordNow
			var after map[string]string
			before := tree(t, reports)
			beforeWrite = func() {
				if err := late(filepath.Join(claude, "CLAUDE.md")); err != nil {
					t.Fatal(err)
				}
				after = tree(t, claude)
				maps.DeleteFunc(after, func(p, _ string) bool { return strings.Contains(p, ".tmp") })
			}
			defer func() { beforeWrite = func() {} }()
			if _, err := Reword(threeFixes[0].ID, "- New words.", opt); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err %v", err)
			}
			if !reflect.DeepEqual(tree(t, claude), after) || !reflect.DeepEqual(tree(t, reports), before) {
				t.Error("the refusal wrote")
			}
		})
	}
}

func TestRewordProjectFix(t *testing.T) {
	f := newProjectFix(t)
	md, global := filepath.Join(f.dir, "CLAUDE.md"), filepath.Join(f.claude, "CLAUDE.md")
	applyAll(t, f.opt, f.fix())
	outside := f.opt
	outside.Project = ""
	refusedReword(t, f.fix().ID, "- New words.", outside, "run coach reword --project "+f.dir)
	want := strings.Replace(get(t, md), markdown(f.fix()), rewordedMarkdown(f.fix(), "- New words."), 1)
	f.opt.Write, f.opt.Now = true, rewordNow
	if _, err := Reword(f.fix().ID, "- New words.", f.opt); err != nil || get(t, md) != want {
		t.Fatalf("%v, got\n%s", err, get(t, md))
	}
	if get(t, global) != "# Global\n" {
		t.Error("the global CLAUDE.md changed")
	}
	if recs, _ := ProjectRecords(f.reports, f.dir); len(recs) != 2 || recs[1].Project != f.dir {
		t.Errorf("records %+v", recs)
	}
	if recs, _ := Records(f.reports); len(recs) != 0 {
		t.Errorf("global records %+v", recs)
	}
}

// In random files around random blocks, only the lines of the named fix differ.
func TestRewordRandomFiles(t *testing.T) {
	rng := rand.New(rand.NewSource(34))
	pieces := []string{"\n", "\r\n", "\n\n", "# Mine\n", ManagedHeading + "\n", "- mine\n", "- mine\r\n", "text \t\n", "<!-- note -->\n", "caf\xe9\n", "```\n"}
	piece := func() string {
		s := ""
		for n := rng.Intn(5); n > 0; n-- {
			s += pieces[rng.Intn(len(pieces))]
		}
		return s
	}
	words := func(tag string) string {
		out := make([]string, 1+rng.Intn(3))
		for i := range out {
			out[i] = fmt.Sprintf("- %s %d of %d.", tag, i, rng.Int())
		}
		return strings.Join(out, "\n")
	}
	for n := 0; n < 10000; n++ {
		recs := make([]Record, 3)
		at := rng.Intn(3)
		head, tail := piece(), ""
		for i := range recs {
			recs[i] = Record{ID: fmt.Sprintf("%012x", i+1), Rule: RuleCorrection, AppliedAt: &applyNow, Change: words("fix")}
			if rng.Intn(2) == 0 {
				recs[i].RewordedAt = &applyNow
			}
			switch {
			case i < at:
				head += recs[i].block() + "\n" + piece()
			case i > at:
				tail += "\n" + piece() + recs[i].block()
			}
		}
		if at == 2 && rng.Intn(2) == 0 {
			tail = "\n" + piece()
		}
		last, next := recs[at], recs[at]
		next.Change, next.RewordedAt = words("new"), &rewordNow
		cur, want := head+last.block()+tail, head+next.block()+tail
		if tail == "" && rng.Intn(2) == 0 {
			cur, want = strings.TrimSuffix(cur, "\n"), strings.TrimSuffix(want, "\n")
		}
		if got, err := replaceBlock(cur, last, next); err != nil || string(got) != want {
			t.Fatalf("file %d: %v\ncur  %q\ngot  %q\nwant %q", n, err, cur, got, want)
		}
	}
}

// A draft's comment keeps its tag, and what the user made of the draft is
// neither sent for the next one nor held against it.
func TestRewordedDraftIsNotSent(t *testing.T) {
	opt, claude, reports := dirs(t)
	m := &Metric{Kind: MetricFriction, Key: "slow"}
	p := Proposal{Rule: RuleDrafted, Source: SourceModel, Title: "Drafted", Target: TargetClaudeMD, Change: "- Drafted line.", Metric: m}
	p.ID = idOf(p)
	applyAll(t, opt, p)
	opt.Write, opt.Now = true, rewordNow
	if _, err := Reword(p.ID, "- Words of the user.", opt); err != nil {
		t.Fatal(err)
	}
	if want := " 2026-11-30 model-drafted reworded 2026-12-18 -->\n- Words of the user.\n"; !strings.Contains(get(t, filepath.Join(claude, "CLAUDE.md")), want) {
		t.Errorf("file %q", get(t, filepath.Join(claude, "CLAUDE.md")))
	}
	recs, _ := Records(reports)
	h := BuildHistory(recs, []Verdict{
		{ID: p.ID, Outcome: OutcomeRegressed, CheckedAt: rewordNow.Add(-time.Hour)},
		{ID: p.ID, Outcome: OutcomeStuck, CheckedAt: rewordNow.Add(time.Hour)},
	}, nil)
	gaps, _ := WithDraftHistory([]Gap{{Key: MetricFriction + ":slow", Metric: *m}}, recs, h)
	if len(gaps) != 1 || gaps[0].Worked != "" || !reflect.DeepEqual(gaps[0].Rejected, []string{"- Drafted line."}) {
		t.Errorf("gaps %+v", gaps)
	}
	if h.Drafted.Stuck != 1 || h.Drafted.Regressed != 0 {
		t.Errorf("the ranking counts %+v", h.Drafted)
	}
}

// An apply, a rewording and a revert of one second keep their order.
func TestHistoryOfARewording(t *testing.T) {
	at := applyNow
	rec := Record{Action: ActionApplied, ID: "x", Rule: RuleHarness, AppliedAt: &at, Label: "2026-11-29"}
	reworded, reverted := rec, Record{Action: ActionReverted, ID: "x", Rule: RuleHarness, RevertedAt: &at}
	reworded.Action, reworded.RewordedAt = ActionReworded, &at
	f := BuildHistory([]Record{reverted, reworded, rec}, nil, nil).Fixes[0]
	if len(f.Episodes) != 2 || f.Episodes[0].Outcome != OutcomeUnchecked || !f.Episodes[1].Reworded ||
		f.Episodes[1].Outcome != OutcomeReverted || f.applies() != 1 {
		t.Errorf("history %+v", f)
	}
}

// A regressed fix that is still in its file names the commands that change it,
// and one that is gone is to be applied again.
func TestStatusOfAFixStillInPlace(t *testing.T) {
	text := "- Read a file before editing or overwriting it."
	base := Record{Action: ActionApplied, ID: "x", AppliedAt: &applyNow, Change: text}
	project, allow := base, base
	project.Project, allow.Change = "/w/it's", "Bash(ls:*)"
	for _, c := range []struct {
		rec    Record
		status string
		next   []string
	}{
		{base, "reword or revert", []string{"weekly-insights coach reword x --text '- NEW WORDS'", "weekly-insights coach revert x"}},
		{project, "reword or revert", []string{`weekly-insights coach reword x --project '/w/it'\''s' --text '- NEW WORDS'`, `weekly-insights coach revert x --project '/w/it'\''s'`}},
		{allow, "revert", []string{"weekly-insights coach revert x"}},
	} {
		p := Proposal{ID: "x", Status: StatusReapplySuggested, Next: nextCommands(c.rec), Verdict: &Verdict{Outcome: OutcomeRegressed}}
		out := TextAll(Result{Proposals: []Proposal{p}}, "t", false)
		if !reflect.DeepEqual(p.Next, c.next) || !strings.Contains(out, ", "+c.status+")") || strings.Contains(out, StatusReapplySuggested) {
			t.Errorf("%q\n%s", p.Next, out)
		}
		for _, n := range c.next {
			if !strings.Contains(out, "next:     "+n+"\n") {
				t.Errorf("no %q in\n%s", n, out)
			}
		}
		if page := HTML(Result{Proposals: []Proposal{p}}, "t"); !strings.Contains(page, c.status) || !strings.Contains(page, "coach revert x") {
			t.Errorf("page\n%s", page)
		}
	}
	gone := Proposal{ID: "x", Status: StatusReapplySuggested, Verdict: &Verdict{Outcome: OutcomeRemoved}}
	if out := TextAll(Result{Proposals: []Proposal{gone}}, "t", false); !strings.Contains(out, StatusReapplySuggested) {
		t.Errorf("a removed fix\n%s", out)
	}
}

// Every rule that reads its measure from the text goes on reading the first
// text, on the trend page too.
func TestRewordedCountsByItsFirstText(t *testing.T) {
	fr := frictionRates[0]
	s := snapshot.Snapshot{Sessions: snapshot.Sessions{Substantive: 12}, Rates: map[string]float64{fr.key: 0.25},
		UserCorrections: []snapshot.UserCorrection{{Session: "s1", Quote: "use the make targets"}, {Session: "s2", Quote: "something else"}}}
	for _, c := range []struct {
		rule, original string
		count          int
		rate           float64
		trend          string
	}{
		{RuleCorrection, `- Repeated correction: "use the make targets"`, 1, 0, snapshot.RateFrictionPerSession},
		{RuleFriction, fr.change, 12, 0.25, fr.key},
	} {
		rec := Record{Action: ActionReworded, Rule: c.rule, Original: c.original, Change: "- Other words."}
		wc, err := Measure(rec, s, nil)
		if err != nil || wc.Count != c.count || wc.Rate != c.rate || TrendMetric(rec) != c.trend {
			t.Errorf("%s: %+v, %v, trend %q", c.rule, wc, err, TrendMetric(rec))
		}
	}
}

// Text that JSON escapes or that looks odd comes back from the record as it
// is in the file, so the fix can be reworded and reverted again.
func TestRewordTextSurvivesTheRecord(t *testing.T) {
	for _, text := range []string{
		"- <b> & \"quotes\" and a \\ backslash",
		"- line\xe2\x80\xa8and\xe2\x80\xa9paragraph separators",
		"- a replacement \xef\xbf\xbd and a byte order \xef\xbb\xbf mark",
		"- cafe\xcc\x81 stays decomposed\xc2\xa0here",
		"- one\r\n- two  \r\n",
	} {
		opt, claude, _ := dirs(t)
		md := filepath.Join(claude, "CLAUDE.md")
		put(t, md, "# Mine\n", 0o600)
		applyAll(t, opt, threeFixes[0])
		opt.Write = true
		for _, step := range []string{text, "- Again.", text} {
			if _, err := Reword(threeFixes[0].ID, step, opt); err != nil {
				t.Fatalf("%q, step %q: %v", text, step, err)
			}
		}
		if _, err := Revert(threeFixes[0].ID, opt); err != nil || get(t, md) != "# Mine\n" {
			t.Errorf("%q: %v, left %q", text, err, get(t, md))
		}
	}
}

// A story with rewordings ranks as the same story without them: each apply
// counts once.
func TestRewordingNeverMovesTheRanking(t *testing.T) {
	const id, otherID = "aaaaaaaaaaaa", "bbbbbbbbbbbb"
	reworded := func(at string) Record {
		d := day(at)
		r := applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02")
		r.Action, r.RewordedAt = ActionReworded, &d
		return r
	}
	other := applyRec(otherID, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02")
	for _, c := range []struct {
		name     string
		outcomes []string // the verdict of each wording, "" for none
		revert   bool
		want     string
	}{
		{"stuck, reworded, stuck", []string{OutcomeStuck, OutcomeStuck}, false, OutcomeStuck},
		{"four regressed wordings", []string{OutcomeRegressed, OutcomeRegressed, OutcomeRegressed, OutcomeRegressed}, false, OutcomeRegressed},
		{"regressed, reworded, reverted at once", []string{OutcomeRegressed, ""}, true, OutcomeReverted},
		{"regressed, reworded, stuck", []string{OutcomeRegressed, OutcomeStuck}, false, OutcomeStuck},
		{"stuck, reworded, not judged yet", []string{OutcomeStuck, OutcomeNotYet}, false, OutcomeStuck},
		{"stuck, reworded, never checked", []string{OutcomeStuck, ""}, false, OutcomeStuck},
		{"never checked, reworded, not judged yet", []string{"", OutcomeNotYet}, false, OutcomeNotYet},
	} {
		t.Run(c.name, func(t *testing.T) {
			recs := []Record{applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"), other}
			plain := recs[:2:2]
			var with, without []Verdict
			for i, o := range c.outcomes {
				if i > 0 {
					recs = append(recs, reworded(fmt.Sprintf("2026-11-%02d", 2+7*i)))
				}
				if o != "" {
					with = append(with, verdictAt(id, o, fmt.Sprintf("2026-11-%02d", 3+7*i)))
				}
			}
			if c.revert {
				r := revertRec(id, RuleHarness, "2026-11-28")
				recs, plain = append(recs, r), append(plain, r)
			} else {
				without = []Verdict{verdictAt(id, c.want, "2026-11-25")}
			}
			for _, beside := range []string{"", OutcomeStuck, OutcomeRegressed} {
				a, b := with[:len(with):len(with)], without[:len(without):len(without)]
				if beside != "" {
					v := verdictAt(otherID, beside, "2026-11-09")
					a, b = append(a, v), append(b, v)
				}
				h, p := BuildHistory(recs, a, nil), BuildHistory(plain, b, nil)
				f, _ := h.ByID(id)
				if len(f.Outcomes) != 1 || f.Outcomes[c.want] != 1 {
					t.Errorf("outcomes %v, want one %s", f.Outcomes, c.want)
				}
				kind := Kind(RuleHarness, TargetClaudeMD)
				got, gotOut := learn(&h, id, kind, 100)
				want, wantOut := learn(&p, id, kind, 100)
				if !reflect.DeepEqual(got, want) || gotOut != wantOut {
					t.Errorf("beside %q: %+v, %t\nwithout the rewordings %+v, %t", beside, got, gotOut, want, wantOut)
				}
			}
		})
	}
	// Records cut by hand: a rewording with no apply before it.
	if h := BuildHistory([]Record{reworded("2026-11-09")}, nil, nil); h.Fixes[0].Outcomes[OutcomeUnchecked] != 1 {
		t.Errorf("%+v", h.Fixes[0])
	}
}

// The lists show the words in the file, even when they hold the first ones.
func TestProposalShowsTheCurrentWords(t *testing.T) {
	first := threeFixes[0]
	words := first.Change + " Always."
	first.Rule, first.Source, first.Metric = RuleDrafted, SourceModel, &Metric{Kind: MetricFriction, Key: "slow"}
	first.ID = idOf(first)
	rec := Record{ID: first.ID, Change: words, Original: first.Change, RewordedAt: &rewordNow}
	res := Propose(Input{ClaudeMD: words, InPlace: map[string]Record{rec.ID: rec}, Drafted: []Proposal{first}})
	if len(res.Proposals) != 1 || res.Proposals[0].Change != first.Change {
		t.Fatalf("%+v", res)
	}
	const status = "already_present, reworded 2026-12-18"
	if out := Text(res, "t"); !strings.Contains(out, status) || !strings.Contains(out, "change:   "+words+"\n") {
		t.Errorf("text\n%s", out)
	}
	if page := HTML(res, "t"); !strings.Contains(page, status) || !strings.Contains(page, "<pre>"+words+"</pre>") {
		t.Errorf("page\n%s", page)
	}
	var project strings.Builder
	writeProject(&project, ProjectRow{Project: "/w", Found: true, Top: &res.Proposals[0]}, nil, "", "")
	if !strings.Contains(project.String(), status) || !strings.Contains(project.String(), "<pre>"+words+"</pre>") {
		t.Errorf("projects page\n%s", project.String())
	}
	// A project's own words go before those of a global fix, whatever the IDs.
	for _, id := range []string{"0", "z"} {
		if r, _ := rewordedFrom(first, map[string]Record{first.ID: rec, id: {ID: id, Original: first.Change, RewordedAt: &rewordNow}}); r.ID != first.ID {
			t.Errorf("words of %s", r.ID)
		}
	}
	if out := ShowText(Shown{Proposal: res.Proposals[0]}); !strings.Contains(out, status) || !strings.Contains(out, words) {
		t.Errorf("show\n%s", out)
	}
}

// A project's fix that is gone comes back with its own first words, whatever a
// fix with the same first words says now.
func TestReapplyShowsWhatApplyAdds(t *testing.T) {
	own := threeFixes[0]
	own.Rule, own.Source, own.Metric = RuleDrafted, SourceModel, &Metric{Kind: MetricFriction, Key: "slow"}
	own.ID = idOf(own)
	for name, h := range map[string]*History{"without history": nil, "with it": {}} {
		in := Input{Drafted: []Proposal{own}, History: h, InPlace: map[string]Record{
			"global": {ID: "global", Change: "- Other.", Original: own.Change, RewordedAt: &rewordNow},
		}, Verdicts: map[string]Verdict{own.ID: {ID: own.ID, Outcome: OutcomeRemoved}}}
		res := Propose(in)
		if len(res.Proposals) != 1 || res.Proposals[0].StatusText() != StatusReapplySuggested || res.Proposals[0].words() != own.Change {
			t.Errorf("%s: %+v", name, res.Proposals)
		}
		in.InPlace[own.ID] = Record{ID: own.ID, Change: "- Own.", Original: own.Change, RewordedAt: &rewordNow}
		if res := Propose(in); len(res.Proposals) != 1 || res.Proposals[0].words() != "- Own." || res.Proposals[0].RewordedAt == nil {
			t.Errorf("%s, still in the file: %+v", name, res.Proposals)
		}
	}
}

// The verdict table scrolls and shrinks on a phone, as on the projects page.
func TestCoachPageFitsAPhone(t *testing.T) {
	page := HTMLWith(Result{}, []Verdict{{ID: "x", Outcome: OutcomeStuck}}, "t")
	for _, want := range []string{`name="viewport"`, "@media(max-width:600px)", `<div class="scroll"><table>`, "</table></div>"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in\n%s", want, page)
		}
	}
}

// Rewording the global fix says nothing about a project's own fix with the
// first words still in its file.
func TestGlobalRewordingLeavesAProjectsFix(t *testing.T) {
	own := threeFixes[0]
	own.Rule, own.Source, own.Metric = RuleDrafted, SourceModel, &Metric{Kind: MetricFriction, Key: "slow"}
	own.ID = idOf(own)
	res := Propose(Input{ClaudeMD: own.Change, Drafted: []Proposal{own}, InPlace: map[string]Record{
		own.ID:   {ID: own.ID, Change: own.Change},
		"global": {ID: "global", Change: "- Other.", Original: own.Change, RewordedAt: &rewordNow},
	}})
	if len(res.Proposals) != 1 || res.Proposals[0].Words != "" || res.Proposals[0].StatusText() != StatusAlreadyPresent {
		t.Errorf("%+v", res.Proposals)
	}
}
