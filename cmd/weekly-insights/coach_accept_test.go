package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/store"
)

// TestAcceptedEditIsJudged: a fix that regressed is edited by hand. The check
// says so and gives the command, nothing judges it until it is accepted, and
// then only a week that starts later does.
func TestAcceptedEditIsJudged(t *testing.T) {
	for _, global := range []bool{true, false} {
		t.Run(map[bool]string{true: "global", false: "project"}[global], func(t *testing.T) {
			h := newProjectHome(t)
			project, scope, dir := h.project, []string{"--project", h.project}, h.project
			if global {
				project, scope, dir = "", nil, h.claude
			}
			h.week(h.project, baseWeek, 10, 2)
			h.week(h.project, afterWeek, 10, 5)
			h.aggregate("2026-01-10", "2026-01-24")
			id := h.applyRule(coach.RuleHarness, projectApplied, scope...)
			if v := h.checkScope(project, projectNow); v.Outcome != coach.OutcomeRegressed {
				t.Fatalf("%+v", v)
			}
			ranked := func() string {
				hist, err := h.history(scope...)
				if err != nil {
					t.Fatal(err)
				}
				kinds, _, _ := strings.Cut(hist, "\n\n")
				return kinds
			}
			before := ranked()

			md := filepath.Join(dir, "CLAUDE.md")
			first := readFile(t, md)
			words := "- Look at the file first."
			edited := strings.Replace(first, "- Read a file before editing or overwriting it.", words, 1)
			if edited == first {
				t.Fatal("the fixture's fix changed")
			}
			writeFile(t, md, edited)
			proposal := func() coach.Proposal {
				t.Helper()
				ps := byRule(h.coach(append(append([]string{}, scope...), afterEnd...)...), coach.RuleHarness)
				if len(ps) != 1 || ps[0].ID != id {
					t.Fatalf("proposals %+v", ps)
				}
				return ps[0]
			}
			accept := "weekly-insights coach accept " + id
			if !global {
				accept += " --project " + coach.ShellQuote(h.project)
			}
			for _, when := range []string{"before a check", "after it"} {
				if p := proposal(); p.StatusText() != "edited" || p.Status != coach.StatusAlreadyPresent || p.Words != words ||
					len(p.Next) != 1 || p.Next[0] != accept || p.Verdict != nil {
					t.Errorf("%s: %+v", when, p)
				}
				if v := h.checkScope(project, projectNow.Add(time.Minute)); v.Outcome != coach.OutcomeEdited || v.Present || v.After != nil {
					t.Fatalf("%+v", v)
				}
			}
			if !global {
				_, reason, err := weekProjectCheck(h.paths(), store.Config{}, loadedOnce(h.paths()), savedOnce(h.paths()), h.reports(), projectNow.Add(time.Minute))
				if err != nil || reason != "1 fix in 1 project: 1 edited" {
					t.Errorf("week: %q, %v", reason, err)
				}
			}
			if got := ranked(); got != before {
				t.Errorf("the edit moved the history:\n%s\nfrom\n%s", got, before)
			}
			if _, text := h.after(id, project, projectNow.Add(time.Hour)); !strings.Contains(text, "in place: no, its words were changed by hand") {
				t.Errorf("show --after:\n%s", text)
			}
			if global {
				// The same fix is no news in a project either.
				ps := byRule(h.coach("--project", h.project), coach.RuleHarness)
				if len(ps) != 1 || ps[0].StatusText() != "edited" || ps[0].Next[0] != accept {
					t.Errorf("project run %+v", ps)
				}
			}
			// Put back, the first words are the fix that regressed again.
			writeFile(t, md, first)
			if p := proposal(); p.StatusText() != "reword or revert" {
				t.Errorf("put back %+v", p)
			}
			writeFile(t, md, edited)

			accepted := projectNow.Add(time.Hour)
			opt := h.options(accepted)
			opt.Project = project
			if _, err := coach.Accept(id, opt); err != nil || readFile(t, md) != edited {
				t.Fatalf("%v\n%s", err, readFile(t, md))
			}
			if p := proposal(); p.StatusText() != "already_present, reworded 2026-01-25" || p.Words != words || p.Next != nil {
				t.Errorf("accepted %+v", p)
			}
			if v := h.checkScope(project, accepted.Add(time.Hour)); v.Outcome != coach.OutcomeNotYet || !v.Present {
				t.Fatalf("%+v", v)
			}
			h.week(h.project, nextWeek, 10, 1)
			h.aggregate("2026-02-07")
			v := h.checkScope(project, time.Date(2026, 2, 8, 1, 0, 0, 0, time.UTC))
			if v.Outcome != coach.OutcomeStuck || v.Weeks != 1 || v.Reason != "6 to 3" || len(v.Earlier) != 1 || v.Earlier[0].Outcome != coach.OutcomeRegressed {
				t.Fatalf("%+v", v)
			}

			// The version before this one reads the line as a rewording.
			line := strings.Split(strings.TrimSpace(readFile(t, filepath.Join(h.reports(), "coach", "applied.jsonl"))), "\n")[1]
			if !strings.HasPrefix(line, `{"action":"reworded","id":"`+id+`"`) || !strings.Contains(line, `"by_hand":true`) || strings.Contains(line, `"backup"`) {
				t.Errorf("saved line %s", line)
			}
		})
	}
}

func TestCoachAcceptCommand(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	id := h.applyRule(coach.RuleHarness, projectApplied)
	md := filepath.Join(h.claude, "CLAUDE.md")
	accept := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := cmdCoachAccept(&out, args)
		return out.String(), err
	}
	for _, args := range [][]string{{}, {id, "other"}} {
		if _, err := accept(args...); err == nil || !strings.HasPrefix(err.Error(), "usage: ") {
			t.Errorf("%q: %v", args, err)
		}
	}
	writeFile(t, md, strings.Replace(readFile(t, md), "- Read a file", "- Always read a file", 1))
	if _, err := accept(id, "--project", ""); err == nil || err.Error() != "--project needs a directory" {
		t.Errorf("an empty --project: %v", err)
	}
	var check bytes.Buffer
	if err := cmdCoachCheck(&check, []string{"--root", h.root, "--claude-dir", h.claude}); err != nil {
		t.Fatal(err)
	}
	if want := "weekly-insights coach accept " + coach.ShellQuote(id) + " --claude-dir " + coach.ShellQuote(h.claude) + "\n"; !strings.HasSuffix(check.String(), want) {
		t.Errorf("check:\n%s\nwant the end %s", check.String(), want)
	}
	before := lstree(t, h.home)
	out, err := accept(id)
	for _, want := range []string{"words on record:\n- Read a file", "coach comment or heading:\n<!-- weekly-insights:" + id, " -->\n- Always read a file",
		"only weeks that start after accepting count", "dry run: nothing was written"} {
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("no %q: %v\n%s", want, err, out)
		}
	}
	if lstree(t, h.home) != before {
		t.Fatal("a dry run changed the home")
	}
	words := readFile(t, md)
	if out, err = accept("--write", id); err != nil || !strings.Contains(out, "CLAUDE.md was not changed") || readFile(t, md) != words {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err = accept(id); err == nil || !strings.Contains(err.Error(), "nothing changed") {
		t.Errorf("twice: %v", err)
	}
}
