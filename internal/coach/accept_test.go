package coach

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Each edit of the middle fix is `edited` to a check, is accepted without
// touching the file, and then the fix is reworded or reverted as any other.
func TestAcceptAnEdit(t *testing.T) {
	p := threeFixes[1]
	block := markdown(p)
	comment, _, _ := strings.Cut(block, "\n")
	for name, c := range map[string]struct{ old, new, words, after string }{
		"a word changed":            {"- Second.", "- Second, by hand.", "- Second, by hand.\n- It goes on.\n- It ends here.", ""},
		"a line added":              {"- It ends here.\n", "- It ends here.\n- One more.\n", p.Change + "\n- One more.", ""},
		"a line taken away":         {"- It goes on.\n", "", "- Second.\n- It ends here.", ""},
		"a note right under it":     {block, block + "  My note.\n", p.Change + "\n  My note.", ""},
		"a note after a blank line": {block, comment + "\n- Mine.\n\nMy note.\n", "- Mine.", "\nMy note.\n"},
		"a heading right under it":  {block, comment + "\n- Mine.\n### Later\n", "- Mine.", "### Later\n"},
		"an indented heading":       {block, comment + "\n- Mine.\n   # Later\n", "- Mine.", "   # Later\n"},
		"an underlined heading":     {block, comment + "\n- Mine.\nLater\n===\n", "- Mine.", "Later\n===\n"},
		"a hashtag is no heading":   {block, comment + "\n- Mine.\n#later\n", "- Mine.\n#later", ""},
		"a fix right under it":      {block + "\n", comment + "\n- Mine.\n", "- Mine.", ""},
	} {
		for _, project := range []bool{false, true} {
			t.Run(name+map[bool]string{true: " project"}[project], func(t *testing.T) {
				opt, claude, reports := dirs(t)
				fixes := append([]Proposal{}, threeFixes...)
				dir, read := claude, Records
				old, edited, want := c.old, c.new, c.words
				if project {
					f := newProjectFix(t)
					opt, dir, reports = f.opt, f.dir, f.reports
					read = func(r string) ([]Record, error) { return ProjectRecords(r, f.dir) }
					for i := range fixes {
						fixes[i] = fixFor(f.dir, fixes[i].Change)
					}
					old, edited = strings.ReplaceAll(old, p.ID, fixes[1].ID), strings.ReplaceAll(edited, p.ID, fixes[1].ID)
				}
				id := fixes[1].ID
				md := filepath.Join(dir, "CLAUDE.md")
				applyAll(t, opt, fixes...)
				put(t, md, strings.Replace(get(t, md), old, edited, 1), 0o640)
				before := get(t, md)

				recs, _ := read(reports)
				rec := recs[1]
				command := "coach accept " + map[bool]string{true: "--project DIR "}[project] + id
				if v := Check(rec, nil, nil, Files{ClaudeMD: before}); v.Outcome != OutcomeEdited || !strings.Contains(v.Reason, command) {
					t.Fatalf("check %+v", v)
				}
				opt.Now = rewordNow
				trees := []map[string]string{tree(t, dir), tree(t, reports)}
				dry, err := Accept(id, opt)
				if err != nil || dry.Was != p.Change || dry.Block != strings.ReplaceAll(comment, p.ID, id)+"\n"+want+"\n" {
					t.Fatalf("dry run %+v, %v", dry, err)
				}
				if !reflect.DeepEqual(trees, []map[string]string{tree(t, dir), tree(t, reports)}) {
					t.Fatal("a dry run changed the trees")
				}
				opt.Write = true
				if a, err := Accept(id, opt); err != nil || a != dry || !reflect.DeepEqual(trees[0], tree(t, dir)) {
					t.Fatalf("%+v, %v", a, err)
				}
				recs, _ = read(reports)
				rec.Action, rec.RewordedAt, rec.Change, rec.Original = ActionReworded, &rewordNow, want, p.Change
				rec.ByHand, rec.Comment, rec.Backup, rec.SHA256 = true, strings.ReplaceAll(comment, p.ID, id), "", hashHex([]byte(before))
				if len(recs) != 4 || !reflect.DeepEqual(recs[3], rec) {
					t.Fatalf("record %+v\nwant %+v", recs[3], rec)
				}
				if v := Check(rec, nil, nil, Files{ClaudeMD: before}); v.Outcome != OutcomeNotYet || !v.Present || !v.AppliedAt.Equal(rewordNow) {
					t.Errorf("check after accepting %+v", v)
				}
				refusedAccept(t, id, opt, "nothing changed")

				opt.Now = rewordNow.Add(time.Hour)
				if _, err := Reword(id, "- Last words.", opt); err != nil {
					t.Fatal(err)
				}
				mine := strings.ReplaceAll(comment, p.ID, id) + "\n" + want + "\n"
				theirs := strings.Replace(rewordedMarkdown(p, "- Last words."), p.ID, id, 1)
				if got := get(t, md); got != strings.Replace(before, mine, theirs, 1) {
					t.Fatalf("reworded\n%s", got)
				}
				if recs, _ = read(reports); recs[4].ByHand || recs[4].Comment != "" || recs[4].Original != p.Change {
					t.Errorf("record of the rewording %+v", recs[4])
				}
				if _, err := Revert(id, opt); err != nil || strings.Contains(get(t, md), id) || !strings.Contains(get(t, md), c.after) {
					t.Fatalf("%v, left\n%s", err, get(t, md))
				}
			})
		}
	}
}

// Accepted words are taken out whole, a second edit is accepted too, and the
// comment a rewording wrote stays the fix's comment.
func TestAcceptTwiceThenRevert(t *testing.T) {
	opt, claude, reports := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	put(t, md, "# Mine\n", 0o600)
	p := threeFixes[0]
	applyAll(t, opt, p)
	opt.Write, opt.Now = true, rewordNow
	if _, err := Reword(p.ID, "- Reworded.", opt); err != nil {
		t.Fatal(err)
	}
	words := "- Reworded."
	for i, next := range []string{"- By hand.", "- By hand again.\nand on"} {
		put(t, md, strings.Replace(get(t, md), words, next, 1), 0o600)
		words = next
		opt.Now = rewordNow.AddDate(0, 0, i+1)
		if _, err := Accept(p.ID, opt); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(get(t, md), rewordedMarkdown(p, words)) {
		t.Errorf("file\n%s", get(t, md))
	}
	if recs, _ := Records(reports); len(recs) != 4 || recs[3].Original != p.Change || recs[3].Baseline == nil {
		t.Errorf("records %+v", recs)
	}
	// Moved with its comment, and at the end of a file without a newline.
	put(t, md, "# Mine\n\nmore\n\n"+strings.TrimSuffix(rewordedMarkdown(p, words), "\n"), 0o600)
	if _, err := Revert(p.ID, opt); err != nil || get(t, md) != "# Mine\n\nmore\n" {
		t.Fatalf("%v, left %q", err, get(t, md))
	}
}

// refusedAccept accepts id and fails unless the error holds want and neither
// directory changed.
func refusedAccept(t *testing.T, id string, opt Options, want string) {
	t.Helper()
	opt.Write = true
	before := []map[string]string{tree(t, opt.ClaudeDir), tree(t, opt.ReportsDir)}
	if _, err := Accept(id, opt); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err %v, want %q", err, want)
	}
	if !reflect.DeepEqual(before, []map[string]string{tree(t, opt.ClaudeDir), tree(t, opt.ReportsDir)}) {
		t.Fatal("a refusal wrote")
	}
}

func TestAcceptRefusesBlock(t *testing.T) {
	p := threeFixes[0]
	block := markdown(p)
	comment, _, _ := strings.Cut(block, "\n")
	for name, c := range map[string]struct{ new, want, outcome string }{
		"as applied":                 {block, "nothing changed", OutcomeNotYet},
		"moved with its comment":     {"moved\n\n" + block, "nothing changed", OutcomeNotYet},
		"comment deleted":            {"- Mine.\n", "0 times, not once", OutcomeRemoved},
		"comment twice":              {comment + "\n- Mine.\n\n" + comment + "\n- Mine too.\n", "2 times, not once", OutcomeRemoved},
		"nothing under it":           {comment + "\n", "no words under its comment", OutcomeRemoved},
		"only marks under it":        {comment + "\n---\n", "no words under its comment", OutcomeRemoved},
		"a heading, then words":      {comment + "\n# Mine\n- Mine.\n", "no words under its comment", OutcomeRemoved},
		"comment and words changed":  {strings.Replace(comment, "2026", "2025", 1) + "\n- Mine.\n", "its comment was changed too; put it back as\n" + comment, OutcomeEdited},
		"not UTF-8":                  {comment + "\n- Mine \xff.\n", "not valid UTF-8", OutcomeEdited},
		"windows line ends":          {strings.ReplaceAll(comment+"\n- Mine.\n", "\n", "\r\n"), "a control character", OutcomeEdited},
		"a terminal escape":          {comment + "\n- Mine \x1b[2J.\n", "a control character", OutcomeEdited},
		"a code fence":               {comment + "\n- Mine.\n```\nx\n\ny\n```\n", "a code fence", OutcomeEdited},
		"another code fence":         {comment + "\n- Mine.\n~~~\nx\n\ny\n~~~\n", "a code fence", OutcomeEdited},
		"a details block":            {comment + "\n- Mine.\n<details>\n<summary>x</summary>\n\ny\n</details>\n", "a <details> block", OutcomeEdited},
		"the end of a details block": {comment + "\n- Mine.\n</DETAILS>\n", "a <details> block", OutcomeEdited},
		"a comment that goes on":     {comment + "\n- Mine.\n<!-- x\n\ny -->\n", "an HTML comment marker", OutcomeEdited},
		"the end of another comment": {comment + "\n- Mine -->.\n", "an HTML comment marker", OutcomeEdited},
	} {
		t.Run(name, func(t *testing.T) {
			opt, claude, reports := dirs(t)
			md := filepath.Join(claude, "CLAUDE.md")
			applyAll(t, opt, p)
			put(t, md, strings.Replace(get(t, md), block, c.new, 1), 0o600)
			refusedAccept(t, p.ID, opt, c.want)
			recs, _ := Records(reports)
			if v := Check(recs[0], nil, nil, Files{ClaudeMD: get(t, md)}); v.Outcome != c.outcome {
				t.Errorf("check %+v, want %s", v, c.outcome)
			}
		})
	}
}

// Where a block ends, by what is right under its words.
func TestBlockEnds(t *testing.T) {
	for under, ends := range map[string]bool{
		"\nx": true, " \t\nx": true, "<!-- weekly-insights:b 2026-11-30 -->\n": true,
		"# One\n": true, "###### Six\n": true, "#\tTab\n": true, "##": true, "##\n": true, "##\r\n": true,
		" # One\n": true, "  ## Two\n": true, "   ### Three\n": true, "   ##": true,
		"Title\n===\n": true, "Title\n---": true, "Title\r\n  =  \r\n": true,
		"####### Seven\n": false, "#######": false, "#tag\n": false, "    # Four spaces\n": false,
		"Text\n": false, "Text\n===x\n": false, "Text\n    ===\n": false, "Text\n=-=\n": false, "---\n": false,
		"- Item\n---\n": false, "2. Item\n---\n": false, "  more\n---\n": false, "> quote\n---\n": false,
	} {
		block := "<!-- weekly-insights:a 2026-11-30 -->\n- Mine.\n"
		want := block
		if !ends {
			want += under
		}
		if b := blockOf("# Top\n\n"+block+under, "a"); b.text != want {
			t.Errorf("under %q the block is %q", under, b.text)
		}
	}
}

func TestAcceptRefusesFileAndRecord(t *testing.T) {
	p := threeFixes[0]
	edit := func(t *testing.T, claude string) string {
		md := filepath.Join(claude, "CLAUDE.md")
		put(t, md, strings.Replace(get(t, md), "- First.", "- Mine.", 1), 0o600)
		return md
	}
	t.Run("symlink", func(t *testing.T) {
		opt, claude, _ := dirs(t)
		applyAll(t, opt, p)
		md := edit(t, claude)
		if err := os.Rename(md, md+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(md+".moved", md); err != nil {
			t.Fatal(err)
		}
		refusedAccept(t, p.ID, opt, md+" is now a symlink")
	})
	t.Run("missing file", func(t *testing.T) {
		opt, claude, _ := dirs(t)
		applyAll(t, opt, p)
		os.Remove(filepath.Join(claude, "CLAUDE.md"))
		refusedAccept(t, p.ID, opt, "no such file")
	})
	t.Run("allow rule", func(t *testing.T) {
		opt, claude, _ := dirs(t)
		put(t, filepath.Join(claude, "settings.json"), settingsFixture, 0o600)
		a := allowProposal("Bash(ls:*)")
		applyAll(t, opt, a)
		refusedAccept(t, a.ID, opt, "it is an allow rule")
	})
	t.Run("reverted", func(t *testing.T) {
		opt, _, _ := dirs(t)
		applyAll(t, opt, p)
		opt.Write = true
		if _, err := Revert(p.ID, opt); err != nil {
			t.Fatal(err)
		}
		refusedAccept(t, p.ID, opt, "already reverted")
	})
	t.Run("project fix without its project", func(t *testing.T) {
		f := newProjectFix(t)
		applyAll(t, f.opt, f.fix())
		f.opt.Project = ""
		refusedAccept(t, f.fix().ID, f.opt, "run coach accept --project "+f.dir)
	})
	for name, old := range map[string]func(*Record){
		"no text": func(r *Record) { r.Change = "" },
		"no time": func(r *Record) { r.AppliedAt = nil },
	} {
		t.Run(name, func(t *testing.T) {
			opt, claude, reports := dirs(t)
			applyAll(t, opt, p)
			recs, _ := Records(reports)
			old(&recs[0])
			b, _ := json.Marshal(recs[0])
			put(t, filepath.Join(reports, "coach", "applied.jsonl"), string(b)+"\n", 0o600)
			md := edit(t, claude)
			refusedAccept(t, p.ID, opt, "too old")
			if name == "no text" && editedWords(recs[0], get(t, md)) != "" {
				t.Error("a check would point to coach accept")
			}
		})
	}
}

// A change of case, spaces or marks is judged on as the same words. Accepting
// it is for the revert, which wants the block exactly as recorded.
func TestAcceptOtherMarks(t *testing.T) {
	opt, claude, reports := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	p := threeFixes[0]
	applyAll(t, opt, p)
	put(t, md, strings.Replace(get(t, md), "- First.", "-  FIRST!", 1), 0o600)
	recs, _ := Records(reports)
	if v := Check(recs[0], nil, nil, Files{ClaudeMD: get(t, md)}); v.Outcome != OutcomeNotYet {
		t.Errorf("check %+v", v)
	}
	refused(t, p.ID, opt, "its block is not as applied")
	opt.Write, opt.Now = true, rewordNow
	if _, err := Accept(p.ID, opt); err != nil {
		t.Fatal(err)
	}
	if _, err := Revert(p.ID, opt); err != nil {
		t.Fatal(err)
	}
}

// An edit found by a check counts for nothing: the words before it keep the
// last verdict that measured them.
func TestEditedNeverCounts(t *testing.T) {
	const id = "aaaaaaaaaaaa"
	recs := []Record{applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02")}
	edited := verdictAt(id, OutcomeEdited, "2026-11-20")
	h := BuildHistory(recs, []Verdict{edited}, nil)
	if k := h.Kinds[0]; k.Edited != 1 || k.Decided != 0 || !strings.HasSuffix(k.counts(), "\t1") {
		t.Errorf("kind %+v", k)
	}
	if s := BuildProjectsHistory([]ProjectHistory{{Project: "/w", History: &h}}).Kinds[0]; s.Edited != 1 {
		t.Errorf("across projects %+v", s)
	}
	regressed := verdictAt(id, OutcomeRegressed, "2026-11-10")
	h = BuildHistory(recs, []Verdict{regressed, edited}, nil)
	if got := outcomes(h.Fixes[0]); !reflect.DeepEqual(got, []string{OutcomeRegressed}) {
		t.Errorf("episodes %v", got)
	}
	if last, _ := latest([]Verdict{regressed, edited}, nil); last[id].Outcome != OutcomeRegressed {
		t.Errorf("latest %+v", last[id])
	}
}

// A check from before `edited` called the edit removed. Once it is accepted that
// counts for nothing, and a draft is not sent as rejected.
func TestAcceptedEditWasNotRemoved(t *testing.T) {
	const id = "aaaaaaaaaaaa"
	m := Metric{Kind: MetricFriction, Key: "slow"}
	applied := applyRec(id, RuleDrafted, TargetClaudeMD, "2026-11-01", "2026-11-02")
	applied.Change, applied.Metric = "- Drafted.", &m
	at := day("2026-11-20")
	taken := applied.reworded("- By hand.", at)
	taken.ByHand = true
	other := taken
	other.ByHand = false
	stuck, removed := verdictAt(id, OutcomeStuck, "2026-11-09"), verdictAt(id, OutcomeRemoved, "2026-11-16")
	for name, c := range map[string]struct {
		rec  Record
		vs   []Verdict
		want string
	}{
		"stuck before":              {taken, []Verdict{stuck, removed}, OutcomeStuck},
		"removed twice":             {taken, []Verdict{stuck, removed, verdictAt(id, OutcomeRemoved, "2026-11-17")}, OutcomeStuck},
		"nothing before":            {taken, []Verdict{removed}, OutcomeUnchecked},
		"reworded, not by hand":     {other, []Verdict{stuck, removed}, OutcomeRemoved},
		"the accepted words, later": {taken, []Verdict{stuck, verdictAt(id, OutcomeRemoved, "2026-11-25")}, OutcomeStuck},
	} {
		recs := []Record{applied, c.rec}
		h := BuildHistory(recs, c.vs, nil)
		if got := h.Fixes[0].Episodes[0].Outcome; got != c.want {
			t.Errorf("%s: first words %s, want %s", name, got, c.want)
		}
		wantRemoved := 0
		if name == "reworded, not by hand" || name == "the accepted words, later" {
			wantRemoved = 1
		}
		if k := h.Kinds[0]; k.Removed != wantRemoved || (c.want == OutcomeStuck && wantRemoved == 0 && k.Stuck != 1) {
			t.Errorf("%s: kind %+v", name, k)
		}
		gaps, _ := WithDraftHistory([]Gap{{Key: MetricFriction + ":slow", Metric: m}}, recs, h)
		if rejected := len(gaps) == 1 && len(gaps[0].Rejected) > 0; rejected != (c.want == OutcomeRemoved) {
			t.Errorf("%s: gaps %+v", name, gaps)
		}
	}
}

// The words of an edit are printed before anything has checked them.
func TestEditedWordsArePrintedPlain(t *testing.T) {
	p := Proposal{ID: "x", Edited: true, Words: "- One \x1b[2J.\n- Two \xff."}
	if out := TextAll(Result{Proposals: []Proposal{p}}, "t", false); !strings.Contains(out, "   change:   - One \\033[2J.\n             - Two \\377.\n") {
		t.Errorf("%q", out)
	}
}
