package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// nextWeek is in the window that ends on 2026-02-07, the first to start after
// a rewording on the 25th of January.
var nextWeek = time.Date(2026, 2, 3, 10, 0, 0, 0, time.UTC)

func (h *projectHome) rewordAt(at time.Time, id, project string) {
	h.t.Helper()
	opt := h.options(at)
	opt.Project = project
	if _, err := coach.Reword(id, "- Look first.\n- Then change it.", opt); err != nil {
		h.t.Fatal(err)
	}
}

// TestRewordIsJudgedApart: the first words regressed and stay so, the coach
// asks for other words, and the new ones are judged against the time before
// any fix by the weeks after them alone, by what the fix always counted.
func TestRewordIsJudgedApart(t *testing.T) {
	for _, global := range []bool{true, false} {
		t.Run(map[bool]string{true: "global", false: "project"}[global], func(t *testing.T) {
			h := newProjectHome(t)
			project, scope, flag := h.project, []string{"--project", h.project}, " --project "+coach.ShellQuote(h.project)
			if global {
				project, scope, flag = "", nil, ""
			}
			h.week(h.project, baseWeek, 10, 2)
			h.week(h.project, afterWeek, 10, 5)
			h.aggregate("2026-01-10", "2026-01-24")
			id := h.applyRule(coach.RuleHarness, projectApplied, scope...)
			if v := h.checkScope(project, projectNow); v.Outcome != coach.OutcomeRegressed || v.Reworded || v.Earlier != nil {
				t.Fatalf("first words %+v", v)
			}
			later := func() coach.Proposal {
				t.Helper()
				ps := byRule(h.coach(append(append([]string{}, scope...), afterEnd...)...), coach.RuleHarness)
				if len(ps) != 1 || ps[0].ID != id {
					t.Fatalf("proposals %+v", ps)
				}
				return ps[0]
			}
			want := []string{"weekly-insights coach reword " + id + flag + " --text '- NEW WORDS'", "weekly-insights coach revert " + id + flag}
			if p := later(); p.StatusText() != "reword or revert" || strings.Join(p.Next, "|") != strings.Join(want, "|") {
				t.Fatalf("%s, next %q", p.StatusText(), p.Next)
			}

			reworded := projectNow.Add(time.Hour)
			h.rewordAt(reworded, id, project)
			if p := later(); p.StatusText() != "already_present, reworded 2026-01-25" || p.Words != "- Look first.\n- Then change it." || p.Next != nil || p.Verdict != nil {
				t.Errorf("after the rewording %+v", p)
			}
			if a, text := h.after(id, project, reworded.Add(time.Minute)); a.Verdict != nil {
				t.Errorf("the first words' verdict is shown for the new ones:\n%s", text)
			}
			v := h.checkScope(project, reworded.Add(time.Hour))
			if v.Outcome != coach.OutcomeNotYet || v.Reason != "no complete 7d window since it was reworded" || !v.Present ||
				len(v.Earlier) != 1 || v.Earlier[0].Outcome != coach.OutcomeRegressed {
				t.Fatalf("new words, no week yet %+v", v)
			}

			h.week(h.project, nextWeek, 10, 1)
			h.aggregate("2026-02-07")
			v = h.checkScope(project, time.Date(2026, 2, 8, 1, 0, 0, 0, time.UTC))
			if v.Outcome != coach.OutcomeStuck || v.Weeks != 1 || v.Reason != "6 to 3" || !v.AppliedAt.Equal(reworded) {
				t.Fatalf("new words %+v", v)
			}
			if out := coach.CheckText([]coach.Verdict{v}); !strings.Contains(out, "reworded 2026-01-25") ||
				!strings.Contains(out, id+"  words of 2026-01-11, reworded 2026-01-25: regressed, 6 to 15") {
				t.Errorf("check:\n%s", out)
			}
			if page := coach.HTMLWith(coach.Result{}, []coach.Verdict{v}, "Coach"); !strings.Contains(page, "<td>reworded 2026-01-25</td>") ||
				!strings.Contains(page, "words of 2026-01-11, reworded 2026-01-25: regressed") {
				t.Errorf("page:\n%s", page)
			}

			hist, err := h.history(scope...)
			if err != nil || !strings.Contains(hist, id+"  words of 2026-01-11, reworded 2026-01-25: regressed, 6 to 15\n") ||
				!strings.Contains(hist, id+"  reworded 2026-01-25: stuck, 6 to 3\n") {
				t.Errorf("history: %v\n%s", err, hist)
			}
			a, text := h.after(id, project, time.Date(2026, 2, 8, 1, 0, 0, 0, time.UTC))
			if a.Verdict == nil || a.Verdict.Outcome != coach.OutcomeStuck || !strings.Contains(text, "reworded: 2026-01-25") || a.Groups[0].Start.Before(reworded) {
				t.Errorf("show --after:\n%s", text)
			}

			// A binary from before rewordings must not take either line for the
			// first words.
			records := readFile(t, filepath.Join(h.reports(), "coach", "applied.jsonl"))
			checks := filepath.Join(h.reports(), "coach", "checks.jsonl")
			if !global {
				checks = h.projectChecks()
			}
			if !strings.Contains(records, `{"action":"reworded","id":"`+id+`"`) || strings.Count(readFile(t, checks), `"id":"`+id+`:reworded"`) != 2 ||
				strings.Contains(readFile(t, checks), `"earlier"`) {
				t.Errorf("saved lines:\n%s\n%s", records, readFile(t, checks))
			}
		})
	}
}

// TestRewordInAWeekWithData: a week that had begun counts for neither words.
func TestRewordInAWeekWithData(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 9)
	id := h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	h.failedAt(afterWeek, afterWeek.Add(time.Hour), afterWeek.Add(3*time.Hour))
	h.rewordAt(afterWeek.Add(2*time.Hour), id, h.project)
	if a, text := h.after(id, h.project, projectNow); a.Groups[0].Kind != coach.GroupRanOn || len(a.Groups[0].Moments) != 1 {
		t.Errorf("a session that ran on past the rewording:\n%s", text)
	}
	v := h.check(projectNow)[0]
	if v.Outcome != coach.OutcomeNotYet || len(v.Earlier) != 1 || v.Earlier[0].Outcome != coach.OutcomeUnchecked {
		t.Fatalf("%+v", v)
	}
	h.week(h.project, nextWeek, 10, 0)
	if v = h.check(time.Date(2026, 2, 8, 1, 0, 0, 0, time.UTC))[0]; v.Outcome != coach.OutcomeStuck || v.Weeks != 2 {
		t.Fatalf("%+v", v)
	}
}

// TestRewordedKeepsItsMeasure: what a fix counts comes from the text
// it was applied with for every rule that reads it.
func TestRewordedKeepsItsMeasure(t *testing.T) {
	h := newProjectHome(t)
	h.add(h.project, baseWeek, nil, editBeforeRead, missingPath)
	h.week(h.project, baseWeek, 9, 0)
	h.add(h.project, nextWeek, nil, editBeforeRead, missingPath)
	h.week(h.project, nextWeek, 9, 0)
	for _, rule := range []string{coach.RuleHarness, coach.RuleShell} {
		id := h.applyRule(rule, projectApplied, "--project", h.project)
		h.rewordOther(id)
	}
	vs := h.check(time.Date(2026, 2, 8, 1, 0, 0, 0, time.UTC))
	if len(vs) != 2 || vs[0].Outcome != coach.OutcomeHolding || vs[1].Outcome != coach.OutcomeHolding {
		t.Fatalf("%+v", vs)
	}
}

func (h *projectHome) rewordOther(id string) {
	h.t.Helper()
	if _, err := coach.Reword(id, "- Other words for "+id+".", h.options(projectNow)); err != nil {
		h.t.Fatal(err)
	}
}

func TestCoachRewordCommand(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	id := h.applyRule(coach.RuleHarness, projectApplied)
	md := filepath.Join(h.claude, "CLAUDE.md")
	reword := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		err := cmdCoachReword(&out, strings.NewReader(stdin), args)
		return out.String(), err
	}
	before := lstree(t, h.home)
	words := filepath.Join(t.TempDir(), "words")
	writeFile(t, words, "- From a file.\r\n- Two lines.\r\n")
	for _, args := range [][]string{{}, {id}, {id, "--text", "- a", "--file", words}, {id, "other", "--text", "- a"}, {"--text", "- a"}} {
		if _, err := reword("", args...); err == nil || !strings.HasPrefix(err.Error(), "usage: ") {
			t.Errorf("%q: %v", args, err)
		}
	}
	bad := filepath.Join(t.TempDir(), "bad")
	writeFile(t, bad, "- Not UTF-8 \xff here.")
	for _, args := range [][]string{{"--text", "- Not UTF-8 \xff here."}, {"--file", bad}, {"--file", "-"}} {
		if _, err := reword("- Not UTF-8 \xff here.", append(args, id, "--write")...); err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
			t.Errorf("%q: %v", args, err)
		}
	}
	out, err := reword("", id, "--text", "- Other words.")
	if err != nil || !strings.Contains(out, "\n+- Other words.\n") || !strings.Contains(out, "dry run: nothing was written") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if lstree(t, h.home) != before {
		t.Fatal("a dry run changed the home")
	}
	for _, c := range []struct {
		stdin, from, want string
	}{{"", words, "-->\n- From a file.\n- Two lines.\n"}, {"- From standard input.\n", "-", "-->\n- From standard input.\n"}} {
		if out, err := reword(c.stdin, "--write", "--file", c.from, id); err != nil || !strings.Contains(out, "backup: ") || !strings.Contains(readFile(t, md), c.want) {
			t.Fatalf("%v\n%s\n%s", err, out, readFile(t, md))
		}
	}
	if _, err := reword("", id, "--file", words+"-none"); !os.IsNotExist(err) {
		t.Errorf("missing file: %v", err)
	}
}

// TestCoachDoesNotOfferTheFirstWordsAgain: a fix that is in the global file in
// other words is not new, there or in a project.
func TestCoachDoesNotOfferTheFirstWordsAgain(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	id := h.applyRule(coach.RuleHarness, projectApplied)
	h.rewordAt(projectNow, id, "")
	if ps := byRule(h.coach(), coach.RuleHarness); len(ps) != 1 || ps[0].Status != coach.StatusAlreadyPresent {
		t.Errorf("%+v", ps)
	}
	if ps := byRule(h.coach("--no-learn"), coach.RuleHarness); len(ps) != 1 || ps[0].Status != coach.StatusAlreadyPresent {
		t.Errorf("--no-learn %+v", ps)
	}
	if ps := byRule(h.coach("--project", h.project), coach.RuleHarness); len(ps) != 1 || ps[0].StatusText() != "already_present, reworded 2026-01-25" {
		t.Errorf("project run %+v", ps)
	}
	md := filepath.Join(h.claude, "CLAUDE.md")
	reworded := readFile(t, md)
	writeFile(t, md, "# Mine\n")
	if ps := byRule(h.coach(), coach.RuleHarness); len(ps) != 1 || ps[0].Status != coach.StatusNew {
		t.Errorf("taken out by hand %+v", ps)
	}
	if v := h.checkScope("", projectNow.Add(time.Hour)); v.Outcome != coach.OutcomeRemoved {
		t.Fatalf("%+v", v)
	}
	if ps := byRule(h.coach(), coach.RuleHarness); len(ps) != 1 || ps[0].StatusText() != coach.StatusReapplySuggested || ps[0].Next != nil {
		t.Errorf("found removed %+v", ps)
	}
	writeFile(t, md, reworded)
	if ps := byRule(h.coach(), coach.RuleHarness); len(ps) != 1 || ps[0].StatusText() != "reword or revert, reworded 2026-01-25" {
		t.Errorf("put back %+v", ps)
	}
}
