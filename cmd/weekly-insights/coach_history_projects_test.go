package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// sibling is another project in the same home. Its session IDs start at
// firstID, so the two never write the same session.
func (h *projectHome) sibling(name string, firstID int) *projectHome {
	h.t.Helper()
	s := *h
	s.project = filepath.Join(h.home, "work", name)
	s.sessions = firstID
	if err := os.MkdirAll(s.project, 0o700); err != nil {
		h.t.Fatal(err)
	}
	return &s
}

// regress applies the read-before-edit fix and checks it against a worse week.
func (h *projectHome) regress() {
	h.t.Helper()
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 5)
	h.applyProjectAt()
	if vs := h.check(projectNow); len(vs) != 1 || vs[0].Outcome != coach.OutcomeRegressed {
		h.t.Fatalf("check %+v", vs)
	}
}

// applyAndRevert leaves the project with no fix applied.
func (h *projectHome) applyAndRevert() {
	h.t.Helper()
	h.week(h.project, baseWeek, 10, 2)
	id, _ := h.applyProjectAt()
	h.revertAt(projectApplied.Add(time.Hour), id)
}

// threeProjects has two stuck fixes in alpha, a regressed one in beta, a
// reverted one in gamma, and a global fix.
func threeProjects(t *testing.T) (alpha, beta, gamma *projectHome) {
	t.Helper()
	h := newProjectHome(t)
	alpha, beta, gamma = h.sibling("alpha", 1000), h.sibling("beta", 2000), h.sibling("gamma", 3000)
	alpha.ranking()
	alpha.stickTwice()
	beta.regress()
	gamma.applyAndRevert()
	opt := h.options(projectApplied)
	opt.Project = ""
	if _, err := coach.Apply(byRule(h.coach(), coach.RuleHarness)[:1], opt); err != nil {
		t.Fatal(err)
	}
	return alpha, beta, gamma
}

func parseProjects(t *testing.T, out string) coach.ProjectsHistory {
	t.Helper()
	var all coach.ProjectsHistory
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return all
}

func projectNames(all coach.ProjectsHistory) []string {
	var out []string
	for _, p := range all.Projects {
		out = append(out, filepath.Base(p.Project))
	}
	return out
}

// TestCoachHistoryProjectsMatchesEachProject is the deciding test: every
// project's part is what coach history --project DIR --json prints, each kind
// is the sum over them, the other two history commands print the same bytes
// before and after, and nothing is written or learned.
func TestCoachHistoryProjectsMatchesEachProject(t *testing.T) {
	alpha, beta, gamma := threeProjects(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := alpha.history(args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}
	global, single := run(), run("--project", beta.project)
	ranked := alpha.later()
	before := lstree(t, alpha.home)

	out := run("--projects", "--json")
	text := run("--projects")

	if lstree(t, alpha.home) != before {
		t.Error("coach history --projects changed the home")
	}
	if got := run(); got != global {
		t.Errorf("coach history changed:\n%s\nwas:\n%s", got, global)
	}
	if got := run("--project", beta.project); got != single {
		t.Errorf("coach history --project changed:\n%s\nwas:\n%s", got, single)
	}
	if got := alpha.later(); !reflect.DeepEqual(got, ranked) || order(got) != "R3 12, R5 9" {
		t.Errorf("ranking %q, was %q", order(got), order(ranked))
	}

	var raw struct {
		Projects []struct {
			Project string
			Found   bool
			History json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	compact := func(b []byte) string {
		t.Helper()
		var c bytes.Buffer
		if err := json.Compact(&c, b); err != nil {
			t.Fatal(err)
		}
		return c.String()
	}
	want := map[string]coach.KindAcross{}
	for _, p := range raw.Projects {
		one := run("--project", p.Project, "--json")
		if !p.Found || compact(p.History) != compact([]byte(one)) {
			t.Errorf("%s, found %v:\n%s\nwant:\n%s", p.Project, p.Found, p.History, one)
		}
		var h coach.History
		if err := json.Unmarshal([]byte(one), &h); err != nil {
			t.Fatal(err)
		}
		for _, k := range h.Kinds {
			sum := want[k.Kind]
			sum.Kind = k.Kind
			sum.Projects++
			from, to := reflect.ValueOf(k), reflect.ValueOf(&sum.KindHistory).Elem()
			for i := range from.NumField() {
				if from.Field(i).CanInt() {
					to.Field(i).SetInt(to.Field(i).Int() + from.Field(i).Int())
				}
			}
			want[k.Kind] = sum
		}
	}
	all := parseProjects(t, out)
	if got := projectNames(all); !slices.Equal(got, []string{"beta", "gamma", "alpha"}) {
		t.Errorf("projects %v", got)
	}
	if len(all.Kinds) != len(want) || len(want) != 1 {
		t.Fatalf("kinds %+v, want %+v", all.Kinds, want)
	}
	for _, k := range all.Kinds {
		if !reflect.DeepEqual(k, want[k.Kind]) {
			t.Errorf("kind %+v, want %+v", k, want[k.Kind])
		}
	}
	// The global fix is R3:claude_md, and is not here.
	if k := all.Kinds[0]; k.Kind != "R3:project_claude_md" || k.Projects != 3 || k.Fixes != 4 || k.Decided != 4 ||
		k.Stuck != 2 || k.Regressed != 1 || k.Reverted != 1 {
		t.Errorf("sum %+v", k)
	}
	if strings.Contains(text, "R3:claude_md") || !strings.Contains(global, "R3:claude_md") {
		t.Errorf("global fixes:\n%s\n%s", text, global)
	}
	if !strings.HasPrefix(text, beta.project+"\n  ") || !strings.Contains(text, "\n"+gamma.project+"\n  ") ||
		!strings.Contains(text, "\nR3:project_claude_md: 2 of 4 decided held or stuck, in 3 projects\n") {
		t.Errorf("text:\n%s", text)
	}
}

// TestCoachHistoryProjectsReverted lists and counts a project whose only fix
// was reverted.
func TestCoachHistoryProjectsReverted(t *testing.T) {
	h := newProjectHome(t)
	h.applyAndRevert()
	out, err := h.history("--projects", "--json")
	if err != nil {
		t.Fatal(err)
	}
	all := parseProjects(t, out)
	if len(all.Projects) != 1 || all.Projects[0].Project != h.project || len(all.Kinds) != 1 || all.Kinds[0].Reverted != 1 {
		t.Errorf("%+v", all)
	}
	out, err = h.history("--projects")
	if err != nil || !strings.Contains(out, "  reverted  applied 1 time\n") || !strings.Contains(out, "  1\n\nOTHER counts") {
		t.Errorf("%v\n%s", err, out)
	}
}

// TestCoachHistoryProjectsOneUnreadable prints the other projects, keeps the
// unread one out of the sums, and fails at the end. A broken applied.jsonl
// stops the command instead.
func TestCoachHistoryProjectsOneUnreadable(t *testing.T) {
	alpha, beta, gamma := threeProjects(t)
	writeFile(t, beta.projectChecks(), "{\n")
	const want = "the history of 1 of 3 projects could not be read"
	out, err := alpha.history("--projects", "--json")
	if err == nil || err.Error() != want {
		t.Errorf("error %v", err)
	}
	all := parseProjects(t, out)
	if got := projectNames(all); !slices.Equal(got, []string{"gamma", "alpha", "beta"}) {
		t.Fatalf("projects %v", got)
	}
	if b := all.Projects[2]; b.History != nil || !strings.Contains(b.Error, "reading checks.jsonl") {
		t.Errorf("unreadable project %+v", b)
	}
	if k := all.Kinds[0]; k.Projects != 2 || k.Fixes != 3 || k.Regressed != 0 {
		t.Errorf("sum %+v", k)
	}
	out, err = alpha.history("--projects")
	if err == nil || err.Error() != want || !strings.Contains(out, beta.project+"\n  error: reading checks.jsonl") ||
		!strings.Contains(out, gamma.project+"\n") || !strings.Contains(out, alpha.project+"\n") {
		t.Errorf("%v\n%s", err, out)
	}

	writeFile(t, filepath.Join(alpha.reports(), "coach", "applied.jsonl"), "{\n")
	if out, err := alpha.history("--projects"); err == nil || !strings.Contains(err.Error(), "reading applied.jsonl") || out != "" {
		t.Errorf("broken applied.jsonl: %v\n%s", err, out)
	}
}

// TestCoachHistoryProjectsDirectoryGone keeps the record of a directory that
// was deleted, or whose parent is a file now, and marks it.
func TestCoachHistoryProjectsDirectoryGone(t *testing.T) {
	h := newProjectHome(t)
	h.regress()
	for name, replace := range map[string]func(){
		"deleted": func() { os.RemoveAll(h.project) },
		"a file": func() {
			writeFile(t, h.project, "")
		},
		"parent is a file": func() {
			os.RemoveAll(filepath.Dir(h.project))
			writeFile(t, filepath.Dir(h.project), "")
		},
	} {
		os.RemoveAll(filepath.Dir(h.project))
		if err := os.MkdirAll(h.project, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := h.history("--projects"); err != nil || strings.Contains(out, "not found") {
			t.Fatalf("%s, before: %v\n%s", name, err, out)
		}
		os.RemoveAll(h.project)
		replace()
		out, err := h.history("--projects")
		if err != nil || !strings.HasPrefix(out, h.project+"  (directory not found)\n  ") || !strings.Contains(out, "  regressed  applied 1 time\n") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		out, err = h.history("--projects", "--json")
		if err != nil {
			t.Fatal(err)
		}
		if p := parseProjects(t, out).Projects[0]; p.Found || p.History == nil || len(p.History.Fixes) != 1 {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

// TestCoachHistoryProjectsOddPath prints a space as it is and a control
// character escaped; the JSON names the path exactly.
func TestCoachHistoryProjectsOddPath(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.applyProjectAt()
	odd := h.sibling("my app\x1b[2J\tx", 0).project
	applied := filepath.Join(h.reports(), "coach", "applied.jsonl")
	var rec coach.Record
	if err := json.Unmarshal([]byte(readFile(t, applied)), &rec); err != nil {
		t.Fatal(err)
	}
	rec.Project = odd
	line, _ := json.Marshal(rec)
	writeFile(t, applied, string(line)+"\n")
	out, err := h.history("--projects")
	if err != nil || strings.ContainsAny(out, "\x1b\t") ||
		!strings.HasPrefix(out, filepath.Join(h.home, "work", `my app\033[2J\011x`)+"\n") {
		t.Errorf("%v\n%q", err, out)
	}
	out, err = h.history("--projects", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if p := parseProjects(t, out).Projects[0]; p.Project != odd || !p.Found {
		t.Errorf("%+v", p)
	}
}

// TestCoachHistoryProjectsNone is the command with no project fix, first with
// no files at all, then with only a global fix.
func TestCoachHistoryProjectsNone(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	none := func(when string) {
		t.Helper()
		before := lstree(t, h.home)
		if out, err := h.history("--projects"); err != nil || out != "no applied fixes for any project\n" {
			t.Errorf("%s: %q, %v", when, out, err)
		}
		if out, err := h.history("--projects", "--json"); err != nil || out != "{\n  \"projects\": [],\n  \"kinds\": []\n}\n" {
			t.Errorf("%s --json: %q, %v", when, out, err)
		}
		if lstree(t, h.home) != before {
			t.Errorf("%s: the command wrote", when)
		}
	}
	none("no files")
	id := byRule(h.coach(), coach.RuleHarness)[0].ID
	if _, err := h.apply("apply", id, "--write"); err != nil {
		t.Fatal(err)
	}
	none("a global fix")
}

// TestCoachHistoryProjectsRefusals come before anything is read: applied.jsonl
// is broken, and no refusal says so.
func TestCoachHistoryProjectsRefusals(t *testing.T) {
	h := newProjectHome(t)
	path := filepath.Join(h.reports(), "coach", "applied.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "{\n")
	const both, dir = "--projects shows every project: leave out --project", "--projects takes no directory: use --project DIR for one project"
	for _, c := range []struct {
		want string
		args []string
	}{
		{both, []string{"--projects", "--project", h.project}},
		{both, []string{"--project", "", "--projects"}},
		{dir, []string{"--projects", h.project}},
		{dir, []string{"--projects", h.project, "--project", h.project}},
	} {
		if out, err := h.history(c.args...); err == nil || err.Error() != c.want || out != "" {
			t.Errorf("%q: %v\n%s", c.args, err, out)
		}
	}
}
