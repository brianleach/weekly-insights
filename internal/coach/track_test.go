package coach

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

const ownText = "- Read the file first."

func midnight(d string) time.Time {
	return day(d).Truncate(24 * time.Hour)
}

// trackOptions is a Claude directory whose CLAUDE.md holds md.
func trackOptions(t *testing.T, md string) (Options, string) {
	t.Helper()
	opt, claude, _ := dirs(t)
	opt.Now = day("2026-12-20")
	target := filepath.Join(claude, "CLAUDE.md")
	put(t, target, md, 0o600)
	return opt, target
}

func problem(t *testing.T, name string) Problem {
	t.Helper()
	p, err := FindProblem(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// tracked is a saved line for edit_before_read, counted from 2026-11-30.
func tracked(t *testing.T, opt Options, text string) Record {
	t.Helper()
	rec, err := NewTracked(text, problem(t, "edit_before_read"), midnight("2026-11-30"), opt)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.SetBaseline(checkSnap("2026-11-29", 12, "canonical"), failing(6, harness("s", "edit_before_read"))); err != nil {
		t.Fatal(err)
	}
	if err := appendRecord(opt.ReportsDir, trackedFile, rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// Every problem on the list is counted by the measurement of its rule, in the
// baseline and in the week after.
func TestTrackEveryProblem(t *testing.T) {
	names := []string{"denied:ls", "denied:git push", "correction:Use the Makefile targets."}
	rules := map[string]bool{}
	for _, p := range Problems() {
		names = append(names, p.Name)
		if p.Words == "" {
			t.Errorf("%s has no plain words", p.Name)
		}
		if !strings.Contains(ProblemsText(), "\n"+p.Name+" ") {
			t.Errorf("%s is not on the list", p.Name)
		}
	}
	if want := len(frictionRates) + len(harnessFixes) + len(shellFixes) + 3; len(names) != want {
		t.Fatalf("%d problems, want %d", len(names), want)
	}
	opt, _ := trackOptions(t, "# Mine\n\n"+ownText+"\n")
	for _, name := range names {
		p := problem(t, name)
		rules[p.Rule] = true
		base, clean := checkSnap("2026-11-29", 12, "canonical"), checkSnap("2026-12-07", 12, "canonical")
		var f failures.Failure
		switch p.Rule {
		case RuleFriction:
			for _, fr := range frictionRates {
				if fr.label == name {
					base.Rates[fr.key] = 0.5
				}
			}
		case RuleCorrection:
			for _, s := range []string{"a", "b", "c", "d"} {
				base.UserCorrections = append(base.UserCorrections, corr(s, "use the makefile targets"))
			}
		case RuleHarness:
			f = harness("s", name)
		case RuleShell:
			f = failures.Failure{Session: "s", Class: failures.ClassShellError, ShellSignature: name}
		case RuleDenied:
			f = denied(1, strings.TrimPrefix(name, "denied:")+" x")[0]
		}
		calls := func(s snapshot.Snapshot) Calls {
			if s.Window.Label == "2026-11-29" && f.Class != "" {
				return failing(6, f)(s)
			}
			return Calls{Read: 12, Sessions: 12}
		}
		rec, err := NewTracked(ownText, p, midnight("2026-11-30"), opt)
		if err != nil {
			t.Fatal(err)
		}
		if err := rec.SetBaseline(base, calls); err != nil {
			t.Fatal(err)
		}
		if text, happened := rec.BaselineText(); !happened {
			t.Errorf("%s: baseline %s", name, text)
		}
		v := Check(rec, []snapshot.Snapshot{base, clean}, calls, Files{ClaudeMD: ownText})
		if v.Outcome != OutcomeStuck || !v.Yours || v.Line != ownText || v.Title != name {
			t.Errorf("%s: %+v", name, v)
		}
	}
	for _, r := range []string{RuleCorrection, RuleFriction, RuleHarness, RuleDenied, RuleShell} {
		if !rules[r] {
			t.Errorf("no problem of %s", r)
		}
	}
}

func TestFindProblemRefuses(t *testing.T) {
	for name, want := range map[string]string{
		"":                       "takes one of these:\nFOR",
		"slow answers":           "takes one of these:\nFOR",
		"R3":                     "takes one of these:\nFOR",
		"denied:":                "needs one command",
		"denied:git push origin": "needs one command",
		"denied:ls | wc":         "needs one command",
		"denied:a`b":             "needs one command",
		"correction: ...":        "needs the words",
		"correction:a\x1b[2J":    "a control character",
		"correction:\xff":        "a control character",
	} {
		if _, err := FindProblem(name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// The line is found by its words as one whole line, and nothing is written.
func TestNewTrackedFindsTheLine(t *testing.T) {
	fix := "<!-- weekly-insights:abc 2026-11-30 -->\n- Theirs.\n"
	for name, c := range map[string]struct{ md, text, want, err string }{
		"as it stands":                      {"# Mine\n" + ownText + "\n", ownText, ownText, ""},
		"by its words":                      {"  * read the FILE first\n", ownText, "* read the FILE first", ""},
		"a last line":                       {"x\n" + ownText, ownText, ownText, ""},
		"windows line ends":                 {"x\r\n" + ownText + "\r\n", ownText, ownText, ""},
		"beside a comment":                  {ownText + " <!-- why -->\n", ownText, ownText, ""},
		"after a comment":                   {"<!-- a\n\nb -->\n" + ownText + "\n", ownText, ownText, ""},
		"once more in comments":             {"<!--\n" + ownText + "\n-->\n" + ownText + "\n", ownText, ownText, ""},
		"after a fix":                       {fix + "\n" + ownText + "\n", ownText, ownText, ""},
		"not there":                         {"# Mine\n", ownText, "", "no whole line"},
		"part of a line":                    {ownText + " Then edit it.\n", ownText, "", "no whole line"},
		"commented out":                     {"<!-- " + ownText + " -->\n", ownText, "", "no whole line"},
		"in an open comment":                {"<!--\n" + ownText + "\n", ownText, "", "no whole line"},
		"twice":                             {ownText + "\n\nread the file first\n", ownText, "", "2 lines"},
		"in a fix":                          {fix, "- Theirs.", "", "the fix abc, which coach check already judges"},
		"right under a fix":                 {fix + ownText + "\n", ownText, "", "the fix abc"},
		"a comment sign in code":            {"Write `<!--` first.\n" + ownText + "\n", ownText, ownText, ""},
		"in two backticks":                  {"Write ``a ` <!--`` first.\n" + ownText + "\n", ownText, ownText, ""},
		"in a block of code":                {"```html\n<!-- a\n```\n" + ownText + "\n", ownText, ownText, ""},
		"in one of tildes":                  {"~~~\n<!-- a\n~~~\n" + ownText + "\n", ownText, ownText, ""},
		"in an open block":                  {"```\n<!-- a\n" + ownText + "\n", ownText, ownText, ""},
		"in an open one of tildes":          {"~~~\n<!-- a\n" + ownText + "\n", ownText, ownText, ""},
		"after two marks":                   {"~~\n<!-- a\n" + ownText + "\n", ownText, "", "no whole line"},
		"in a block of four":                {"````\n```\n<!-- a\n```\n<!-- b\n````\n" + ownText + "\n", ownText, ownText, ""},
		"in a block in a list":              {"- ```\n  <!-- a\n  ```\n" + ownText + "\n", ownText, ownText, ""},
		"in a numbered list":                {"1. x\n2) ```\n   <!-- a\n   ```\n" + ownText + "\n", ownText, ownText, ""},
		"in a block in a quote":             {"> ```\n> <!-- a\n> ```\n" + ownText + "\n", ownText, ownText, ""},
		"in a list in a quote":              {"> - ```\n>   <!-- a\n>   ```\n" + ownText + "\n", ownText, ownText, ""},
		"code of three marks":               {"Write ``` `` <!-- ``` first.\n" + ownText + "\n", ownText, ownText, ""},
		"after a block closed late":         {"```\n```go\n```\n<!--\n" + ownText + "\n", ownText, "", "no whole line"},
		"after a block of four":             {"````\n```\n````\n<!--\n" + ownText + "\n", ownText, "", "no whole line"},
		"after an open quoted block":        {"> ```\n> x\n<!--\n" + ownText + "\n", ownText, "", "no whole line"},
		"after an open block in a list":     {"- ```\n  x\n\n<!--\n" + ownText + "\n", ownText, "", "no whole line"},
		"an open mark, then a comment":      {"a ` b <!--\n" + ownText + "\n", ownText, "", "no whole line"},
		"code of one mark on a line":        {"```x```\n<!--\n" + ownText + "\n", ownText, "", "no whole line"},
		"a blank line in a block in a list": {"- ```\n  x\n\n  <!-- a\n  ```\n" + ownText + "\n", ownText, ownText, ""},
		"after a block in a quote":          {"> ```\n> x\n> ```\n> <!--\n> " + ownText + "\n> -->\n", ownText, "", "no whole line"},
		"code, then a comment":              {"`x` <!--\n" + ownText + "\n", ownText, "", "no whole line"},
		"a backtick in a comment":           {"<!-- a`b\n" + ownText + "\n--> `\n", ownText, "", "no whole line"},
		"a commented block":                 {"<!--\n```\n" + ownText + "\n```\n-->\n", ownText, "", "no whole line"},
		"two lines":                         {"- a\n- b\n", "- a\n- b", "", "more than one line"},
		"no words":                          {"---\n", "---", "", "no words"},
		"a control character":               {"- a\x1b[2J\n", "- a\x1b[2J", "", "a control character"},
		"one in the file":                   {"- a\x07b\n", "- a b", "", "a control character"},
		"not UTF-8":                         {"- a\xff\n", "- a\xff", "", "not UTF-8"},
	} {
		for _, project := range []bool{false, true} {
			opt, target := trackOptions(t, c.md)
			if project {
				f := newProjectFix(t)
				opt = f.opt
				opt.Now = day("2026-12-20")
				target = filepath.Join(opt.Project, "CLAUDE.md")
				put(t, target, c.md, 0o600)
			}
			rec, err := NewTracked(c.text, problem(t, "sleep_chain"), midnight("2026-11-30"), opt)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Errorf("%s: %v", name, err)
				}
			} else if err != nil || rec.Change != c.want || rec.Project != opt.Project {
				t.Errorf("%s: %+v, %v", name, rec, err)
			}
			if get(t, target) != c.md {
				t.Errorf("%s: CLAUDE.md changed", name)
			}
			if _, err := os.Stat(filepath.Join(opt.ReportsDir, "coach", trackedFile)); err == nil {
				t.Errorf("%s: something was written", name)
			}
		}
	}
	opt, target := trackOptions(t, "")
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if _, err := NewTracked(ownText, problem(t, "sleep_chain"), midnight("2026-11-30"), opt); err == nil || !strings.Contains(err.Error(), "there is no ") {
		t.Errorf("no file: %v", err)
	}
}

func TestWeekBefore(t *testing.T) {
	month := checkSnap("2026-12-05", 12, "canonical")
	month.Window.Days = 30
	noon := checkSnap("2026-12-05", 12, "canonical")
	noon.Window.End = "2026-12-05T12:00:00Z"
	first := checkSnap("2026-11-28", 12, "canonical")
	noEnd := checkSnap("2026-12-05", 12, "canonical")
	noEnd.Window.End = ""
	for name, c := range map[string]struct {
		snaps   []snapshot.Snapshot
		from    string
		project bool
		want    string
	}{
		"the day after":             {[]snapshot.Snapshot{first, noon}, "2026-12-06T00:00:00Z", false, "2026-12-05"},
		"in any order":              {[]snapshot.Snapshot{noon, first}, "2026-12-06T00:00:00Z", false, "2026-12-05"},
		"the day it ended":          {[]snapshot.Snapshot{first, noon}, "2026-12-05T00:00:00Z", false, "2026-11-28"},
		"later that day":            {[]snapshot.Snapshot{first, noon}, "2026-12-05T13:00:00Z", false, "2026-12-05"},
		"later that day, a project": {[]snapshot.Snapshot{first, noon}, "2026-12-05T13:00:00Z", true, "2026-11-28"},
		"no end saved, that day":    {[]snapshot.Snapshot{first, noEnd}, "2026-12-05T13:00:00Z", false, "2026-11-28"},
		"another length is no week": {[]snapshot.Snapshot{first, month}, "2026-12-06T00:00:00Z", false, "2026-11-28"},
		"nothing before":            {[]snapshot.Snapshot{noon}, "2026-12-01T00:00:00Z", false, ""},
		"nothing saved":             {nil, "2026-12-01T00:00:00Z", false, ""},
		"a label that is not a day": {[]snapshot.Snapshot{{Window: snapshot.Window{Label: "x", Days: 7}}}, "2026-12-01T00:00:00Z", false, ""},
	} {
		from, err := time.Parse(time.RFC3339, c.from)
		if err != nil {
			t.Fatal(err)
		}
		s, ok := WeekBefore(c.snaps, from, c.project)
		if s.Window.Label != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q, %t", name, s.Window.Label, ok)
		}
	}
}

// A window that starts with the last second of the day before --since is judged,
// one that starts earlier is not, and a fix gets no such second.
func TestTrackedWindowsStartOnTheDay(t *testing.T) {
	from := midnight("2026-12-06")
	rec := Record{Action: ActionTracked, AppliedAt: &from, Label: "2026-12-05", Days: 7}
	week := func(start time.Time) snapshot.Snapshot {
		return snapshot.Snapshot{Window: snapshot.Window{Label: "2026-12-12", Days: 7, Start: start.Format(time.RFC3339)}}
	}
	for ago, want := range map[time.Duration]int{0: 1, time.Second: 1, 2 * time.Second: 0} {
		if _, after := JudgedWindows(rec, []snapshot.Snapshot{week(from.Add(-ago))}); len(after) != want {
			t.Errorf("a window %s before the day: %d judged", ago, len(after))
		}
	}
	fix := rec
	fix.Action = ActionApplied
	if _, after := JudgedWindows(fix, []snapshot.Snapshot{week(from.Add(-time.Second))}); len(after) != 0 {
		t.Error("a fix was judged on a window that began before it")
	}
	for since, want := range map[string]string{"2026-12-06": "2026-12-12", "2026-12-07": "2026-12-19"} {
		at := midnight(since)
		rec.AppliedAt = &at
		_, after, err := ProjectWindowEnds(rec, day("2026-12-20"))
		if err != nil || len(after) == 0 || after[0].Format("2006-01-02") != want {
			t.Errorf("since %s: %v, %v", since, after, err)
		}
	}
}

func TestSetBaselineRefuses(t *testing.T) {
	opt, _ := trackOptions(t, ownText+"\n")
	edit := harness("s", "edit_before_read")
	facets := func(n, with int) snapshot.Snapshot {
		s := checkSnap("2026-11-29", n, "canonical")
		s.Sessions.WithFacets, s.Sessions.FacetSource = with, map[string]int{"canonical": with}
		return s
	}
	builtin := facets(24, 24)
	builtin.Sessions.FacetSource = map[string]int{"canonical": 23, "builtin": 1}
	for name, c := range map[string]struct {
		problem string
		week    snapshot.Snapshot
		calls   func(snapshot.Snapshot) Calls
		want    string
	}{
		"few sessions":     {"edit_before_read", facets(9, 9), failing(6, edit), "9 substantive sessions, fewer than 10"},
		"lost transcripts": {"edit_before_read", facets(12, 12), failingIn(11, 6, edit), "11 of 12 transcripts read"},
		"no facets":        {"unverified_claim", facets(12, 0), nil, "0 of 12 facets read"},
		"few facets":       {"unverified_claim", facets(24, 11), nil, "11 of 24 facets read"},
		"half the facets":  {"unverified_claim", facets(24, 12), nil, ""},
		// A correction is counted in sessions, so half of them is half the count.
		"half, a correction":         {"correction:Use tabs.", facets(24, 12), nil, "in the week that ended 2026-11-29, 12 of 24 sessions have no facets"},
		"all but one, a correction":  {"correction:Use tabs.", facets(24, 23), nil, "1 of 24 sessions have no facets"},
		"one builtin, a correction":  {"correction:Use tabs.", builtin, nil, "1 of 24 sessions have no facets"},
		"every facet, a correction":  {"correction:Use tabs.", facets(24, 24), nil, ""},
		"one builtin, for its rates": {"unverified_claim", builtin, nil, ""},
	} {
		rec, err := NewTracked(ownText, problem(t, c.problem), midnight("2026-11-30"), opt)
		if err != nil {
			t.Fatal(err)
		}
		err = rec.SetBaseline(c.week, c.calls)
		if c.want == "" {
			if err != nil || rec.Baseline == nil || rec.Label != "2026-11-29" || rec.Days != 7 {
				t.Errorf("%s: %+v, %v", name, rec, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) || rec.Baseline != nil {
			t.Errorf("%s: %+v, %v", name, rec, err)
		}
	}
}

func TestCheckTrackedLine(t *testing.T) {
	opt, _ := trackOptions(t, ownText+"\n")
	rec := tracked(t, opt, ownText)
	base := checkSnap("2026-11-29", 12, "canonical")
	after := []snapshot.Snapshot{base, checkSnap("2026-12-07", 12, "canonical")}
	edit := harness("s", "edit_before_read")
	for name, c := range map[string]struct {
		md           string
		snaps        []snapshot.Snapshot
		n            int
		want, reason string
	}{
		"stuck":         {ownText, after, 0, OutcomeStuck, "6 to 0"},
		"holding":       {ownText, after, 5, OutcomeHolding, "6 to 5, within the noise floor"},
		"regressed":     {"x\n" + ownText + "\n", after, 12, OutcomeRegressed, "6 to 12"},
		"not yet":       {ownText, after[:1], 0, OutcomeNotYet, "no complete 7d window since 2026-11-30"},
		"twice by now":  {ownText + "\n" + ownText, after, 0, OutcomeStuck, "6 to 0"},
		"edited":        {"- Read the whole file first.", after, 0, OutcomeNotFound, "no whole line of CLAUDE.md says this any more"},
		"taken out":     {"", after, 0, OutcomeNotFound, "no whole line of CLAUDE.md says this any more"},
		"commented out": {"<!-- " + ownText + " -->", after, 0, OutcomeNotFound, "no whole line of CLAUDE.md says this any more"},
	} {
		v := Check(rec, c.snaps, failing(c.n, edit), Files{ClaudeMD: c.md})
		if v.Outcome != c.want || v.Reason != c.reason || v.Present != (c.want != OutcomeNotFound) {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

// A later week with facets missing gives a correction a verdict only when it is
// the same whatever the sessions not read hold.
func TestCheckTrackedCorrection(t *testing.T) {
	opt, _ := trackOptions(t, ownText+"\n")
	week := func(label string, with, hits int) snapshot.Snapshot {
		s := checkSnap(label, 24, "canonical")
		s.Sessions.WithFacets, s.Sessions.FacetSource = with, map[string]int{"canonical": with}
		for i := range hits {
			s.UserCorrections = append(s.UserCorrections, corr(string(rune('a'+i)), "Use tabs."))
		}
		return s
	}
	for name, c := range map[string]struct {
		before, with, hits int
		want, reason       string
		needs              bool
	}{
		"every facet":              {4, 24, 8, OutcomeRegressed, "4 to 8", false},
		"half, none seen":          {4, 12, 0, OutcomeUnmeasurable, "window 2026-12-07: 12 of 24 facets read", true},
		"half, as many":            {4, 12, 4, OutcomeUnmeasurable, "window 2026-12-07: 12 of 24 facets read", true},
		"half, already more":       {4, 12, 8, OutcomeRegressed, "4 to 8, 12 of 24 facets read", false},
		"most, fewer":              {8, 16, 2, OutcomeUnmeasurable, "window 2026-12-07: 16 of 24 facets read", true},
		"most, fewer in any case":  {8, 22, 2, OutcomeStuck, "8 to 2, 22 of 24 facets read", false},
		"most, the same in effect": {8, 23, 8, OutcomeHolding, "8 to 8, within the noise floor, 23 of 24 facets read", false},
		"no facets":                {4, 0, 0, OutcomeUnmeasurable, "window 2026-12-07: 0 of 24 facets read", true},
	} {
		rec, err := NewTracked(ownText, problem(t, "correction:Use tabs."), midnight("2026-11-30"), opt)
		if err != nil {
			t.Fatal(err)
		}
		base := week("2026-11-29", 24, c.before)
		if err := rec.SetBaseline(base, nil); err != nil {
			t.Fatal(err)
		}
		snaps := []snapshot.Snapshot{base, week("2026-12-07", c.with, c.hits)}
		v := Check(rec, snaps, nil, Files{ClaudeMD: ownText})
		if v.Outcome != c.want || v.Reason != c.reason || (v.NeedsFacets.Label == "2026-12-07") != c.needs {
			t.Errorf("%s: %+v, needs %q", name, v, v.NeedsFacets.Label)
		}
		// Too few sessions in the last week: facets of the one before do not help.
		if v := Check(rec, append(snaps, checkSnap("2026-12-14", 3, "canonical")), nil, Files{ClaudeMD: ownText}); v.NeedsFacets.Label != "" {
			t.Errorf("%s, then a short week: needs %q", name, v.NeedsFacets.Label)
		}
	}
	// Facets would not help when something else is in the way as well.
	rec, err := NewTracked(ownText, problem(t, "correction:Use tabs."), midnight("2026-11-30"), opt)
	if err != nil {
		t.Fatal(err)
	}
	base := week("2026-11-29", 24, 4)
	if err := rec.SetBaseline(base, nil); err != nil {
		t.Fatal(err)
	}
	short, shortBase := week("2026-12-07", 5, 0), base
	short.Sessions.Substantive, shortBase.Sessions.Substantive = 9, 9
	bare := rec
	bare.Baseline = nil
	half := week("2026-12-07", 12, 0)
	for name, c := range map[string]struct {
		rec   Record
		snaps []snapshot.Snapshot
	}{
		"a short week":       {rec, []snapshot.Snapshot{base, short}},
		"no saved baseline":  {rec, []snapshot.Snapshot{half}},
		"a short baseline":   {rec, []snapshot.Snapshot{shortBase, half}},
		"none in the record": {bare, []snapshot.Snapshot{base, half}},
	} {
		if v := Check(c.rec, c.snaps, nil, Files{ClaudeMD: ownText}); v.Outcome != OutcomeUnmeasurable || v.NeedsFacets.Label != "" {
			t.Errorf("%s: %+v", name, v)
		}
	}
	// The baseline was counted when every facet was there. One replaced since then
	// takes nothing from it.
	mixed := week("2026-11-29", 24, 3)
	mixed.Sessions.FacetSource = map[string]int{"canonical": 23, "builtin": 1}
	if v := Check(rec, []snapshot.Snapshot{mixed, week("2026-12-07", 24, 8)}, nil, Files{ClaudeMD: ownText}); v.Outcome != OutcomeRegressed || v.Reason != "4 to 8" {
		t.Errorf("a baseline with a facet replaced: %+v", v)
	}
}

// The other tracked lines keep the rules of the fixes: a part of the facets can
// speak for a rate, a lost transcript is no verdict, and facets are no help.
func TestCheckTrackedLineWithFilesMissing(t *testing.T) {
	opt, _ := trackOptions(t, ownText+"\n")
	rate := func(label string, with int, r float64) snapshot.Snapshot {
		s := checkSnap(label, 24, "canonical")
		s.Sessions.WithFacets, s.Rates[snapshot.RateUnverifiedClaim] = with, r
		return s
	}
	edit := harness("s", "edit_before_read")
	lose := func(s snapshot.Snapshot) Calls {
		if s.Window.Label == "2026-11-29" {
			return failing(6, edit)(s)
		}
		return failingIn(11, 0, edit)(s)
	}
	for name, c := range map[string]struct {
		problem      string
		base, after  snapshot.Snapshot
		want, reason string
	}{
		"half the facets":   {"unverified_claim", rate("2026-11-29", 24, 0.5), rate("2026-12-07", 12, 0), OutcomeStuck, "0.5/session to 0/session, 12 of 24 facets read"},
		"few facets":        {"unverified_claim", rate("2026-11-29", 24, 0.5), rate("2026-12-07", 11, 0), OutcomeUnmeasurable, "window 2026-12-07: 11 of 24 facets read"},
		"a lost transcript": {"edit_before_read", rate("2026-11-29", 24, 0), rate("2026-12-07", 24, 0), OutcomeUnmeasurable, "window 2026-12-07: 11 of 12 transcripts read"},
	} {
		rec, err := NewTracked(ownText, problem(t, c.problem), midnight("2026-11-30"), opt)
		if err != nil {
			t.Fatal(err)
		}
		if err := rec.SetBaseline(c.base, lose); err != nil {
			t.Fatal(err)
		}
		v := Check(rec, []snapshot.Snapshot{c.base, c.after}, lose, Files{ClaudeMD: ownText})
		if v.Outcome != c.want || v.Reason != c.reason || v.NeedsFacets.Label != "" {
			t.Errorf("%s: %+v, needs %q", name, v, v.NeedsFacets.Label)
		}
	}
}

// Nothing that reads the coach's own fixes sees a tracked line, and no command
// on a fix touches it.
func TestTrackedLineIsNoFix(t *testing.T) {
	opt, target := trackOptions(t, ownText+"\n")
	opt.Write = true
	rec := tracked(t, opt, ownText)
	if err := AppendTrackedChecks(opt.ReportsDir, []Verdict{{ID: rec.ID, Rule: rec.Rule, Outcome: OutcomeRegressed, CheckedAt: opt.Now}}); err != nil {
		t.Fatal(err)
	}
	recs, err := allRecords(opt.ReportsDir)
	vs, verr := AllVerdicts(opt.ReportsDir)
	if err != nil || verr != nil || len(recs) != 0 || len(vs) != 0 {
		t.Errorf("records %+v, verdicts %+v, %v, %v", recs, vs, err, verr)
	}
	project := t.TempDir()
	before := tree(t, filepath.Dir(opt.ReportsDir))
	md := get(t, target)
	_, revert := Revert(rec.ID, opt)
	_, reword := Reword(rec.ID, "- Other words.", opt)
	_, accept := Accept(rec.ID, opt)
	_, show := AppliedFix(opt.ReportsDir, "", rec.ID)
	opt.Project = project
	_, inProject := AppliedFix(opt.ReportsDir, opt.Project, rec.ID)
	for name, err := range map[string]error{"revert": revert, "reword": reword, "accept": accept} {
		if err == nil || !strings.Contains(err.Error(), "it is your own line") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, err := range map[string]error{"show": show, "show in a project": inProject} {
		if err == nil || !strings.Contains(err.Error(), "coach show --after is for fixes only: "+rec.ID+" is your own line") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if get(t, target) != md || !reflect.DeepEqual(tree(t, filepath.Dir(opt.ReportsDir)), before) {
		t.Error("a refusal wrote something")
	}
}

func TestTrackTwiceAndUntrack(t *testing.T) {
	opt, target := trackOptions(t, ownText+"\n- Other.\n")
	opt.Write = true
	rec := tracked(t, opt, ownText)
	other := tracked(t, opt, "- Other.")
	if _, err := NewTracked("read the file first", problem(t, "edit_before_read"), midnight("2026-12-01"), opt); err == nil || !strings.Contains(err.Error(), "tracked for that already, as "+rec.ID) {
		t.Errorf("tracked twice: %v", err)
	}
	if again, err := NewTracked(ownText, problem(t, "sleep_chain"), midnight("2026-12-01"), opt); err != nil || again.ID == rec.ID {
		t.Errorf("for another problem: %+v, %v", again, err)
	}
	inProject := opt
	inProject.Project = t.TempDir()
	put(t, filepath.Join(inProject.Project, "CLAUDE.md"), ownText, 0o600)
	if again, err := NewTracked(ownText, problem(t, "edit_before_read"), midnight("2026-12-01"), inProject); err != nil || again.ID == rec.ID {
		t.Errorf("in a project: %+v, %v", again, err)
	}
	active := func() []string {
		recs, err := TrackedRecords(opt.ReportsDir, "")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range ActiveTracked(recs) {
			out = append(out, r.ID)
		}
		return out
	}
	dry := opt
	dry.Write = false
	if _, err := Untrack(rec.ID, dry); err != nil || !slices.Equal(active(), []string{rec.ID, other.ID}) {
		t.Errorf("a dry run: %v, %v", active(), err)
	}
	// The file need not be there.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if got, err := Untrack(rec.ID, opt); err != nil || got.Change != ownText || !slices.Equal(active(), []string{other.ID}) {
		t.Errorf("untrack: %+v, %v, %v", got, active(), err)
	}
	if _, err := os.Stat(target); err == nil {
		t.Error("untrack wrote CLAUDE.md")
	}
	elsewhere := opt
	elsewhere.Project = "/work/demo"
	for _, c := range []struct {
		id   string
		opt  Options
		want string
	}{
		{rec.ID, opt, "not tracked any more"},
		{"bbbbbbbbbbbb", opt, "no line you track"},
		{other.ID, elsewhere, "leave out --project"},
	} {
		if _, err := Untrack(c.id, c.opt); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.want, err)
		}
	}
	if err := appendRecord(opt.ReportsDir, trackedFile, Record{Action: ActionTracked, ID: "cccccccccccc", Project: "/work/demo", AppliedAt: &opt.Now}); err != nil {
		t.Fatal(err)
	}
	if _, err := Untrack("cccccccccccc", opt); err == nil || !strings.Contains(err.Error(), "add --project '/work/demo'") {
		t.Errorf("a project's line: %v", err)
	}
	if !slices.Equal(active(), []string{other.ID}) {
		t.Errorf("the global lines hold a project's: %v", active())
	}
}

// A line of tracked.jsonl without its times is passed over, and breaks nothing.
func TestTrackedLineWithoutTimes(t *testing.T) {
	opt, _ := trackOptions(t, ownText+"\n")
	at := midnight("2026-11-30")
	for id, r := range map[string]Record{"dddddddddddd": {}, "eeeeeeeeeeee": {AppliedAt: &at}, "ffffffffffff": {TrackedAt: &at}} {
		r.Action, r.ID, r.Change = ActionTracked, id, ownText
		if err := appendRecord(opt.ReportsDir, trackedFile, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := AppendTrackedChecks(opt.ReportsDir, []Verdict{{ID: "eeeeeeeeeeee", Outcome: OutcomeStuck, CheckedAt: at}}); err != nil {
		t.Fatal(err)
	}
	recs, err := TrackedRecords(opt.ReportsDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if active := ActiveTracked(recs); len(active) != 1 || active[0].ID != "eeeeeeeeeeee" {
		t.Errorf("active: %+v", active)
	}
	if ls, err := OwnLines(opt.ReportsDir, ""); err != nil || len(ls) != 0 {
		t.Errorf("own lines: %+v, %v", ls, err)
	}
}

func TestOwnLines(t *testing.T) {
	opt, _ := trackOptions(t, ownText+"\n")
	opt.Write = true
	rec := tracked(t, opt, ownText)
	check := func(outcome, at string) {
		t.Helper()
		if err := AppendTrackedChecks(opt.ReportsDir, []Verdict{{ID: rec.ID, Outcome: outcome, Reason: "why " + at, CheckedAt: day(at)}}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(outcome, text string) {
		t.Helper()
		ls, err := OwnLines(opt.ReportsDir, "")
		if err != nil || len(ls) != 1 || ls[0].Outcome != outcome || ls[0].Line != ownText || ls[0].For != "edit_before_read" {
			t.Fatalf("want %s: %+v, %v", outcome, ls, err)
		}
		if out := OwnLinesText(ls); !strings.Contains(out, text) {
			t.Errorf("no %q in:\n%s", text, out)
		}
	}
	want(OutcomeUnchecked, "  never       unchecked")
	check(OutcomeStuck, "2026-12-10") // before it was tracked
	want(OutcomeUnchecked, "  never       unchecked")
	check(OutcomeStuck, "2026-12-21")
	want(OutcomeStuck, "  2026-12-21  stuck, why 2026-12-21")
	check(OutcomeUnmeasurable, "2026-12-22")
	want(OutcomeStuck, "  2026-12-22  stuck, why 2026-12-21")
	check(OutcomeNotFound, "2026-12-23")
	want(OutcomeNotFound, "  2026-12-23  not found")
	opt.Now = day("2026-12-24")
	if _, err := Untrack(rec.ID, opt); err != nil {
		t.Fatal(err)
	}
	want(OutcomeNotFound, "2026-11-30, untracked 2026-12-24")
	opt.Now = day("2026-12-25")
	tracked(t, opt, ownText)
	want(OutcomeUnchecked, "2026-11-30  never       unchecked")
	if ls, err := OwnLines(opt.ReportsDir, "/work/demo"); err != nil || len(ls) != 0 {
		t.Errorf("another project's: %+v, %v", ls, err)
	}
}
