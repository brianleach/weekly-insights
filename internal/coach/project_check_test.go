package coach

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestProjectWindowEnds(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		name, label  string
		days         int
		applied, now string
		after        []string
	}{
		{"nothing complete yet", "2026-01-10", 7, "2026-01-10T12:00:00Z", "2026-01-17T23:59:58Z", nil},
		{"complete at the second it ends", "2026-01-10", 7, "2026-01-10T12:00:00Z", "2026-01-17T23:59:59Z",
			[]string{"2026-01-17T23:59:59Z"}},
		{"applied as the window starts", "2026-01-10", 7, "2026-01-10T23:59:59Z", "2026-01-20T00:00:00Z",
			[]string{"2026-01-17T23:59:59Z"}},
		{"applied just after it starts", "2026-01-10", 7, "2026-01-11T00:00:00Z", "2026-01-24T23:59:59Z",
			[]string{"2026-01-24T23:59:59Z"}},
		{"now inside the third window", "2026-01-10", 7, "2026-01-10T12:00:00Z", "2026-01-28T00:00:00Z",
			[]string{"2026-01-17T23:59:59Z", "2026-01-24T23:59:59Z"}},
		{"days 0 is 7", "2026-01-10", 0, "2026-01-10T12:00:00Z", "2026-01-18T00:00:00Z",
			[]string{"2026-01-17T23:59:59Z"}},
		{"days 14", "2026-01-10", 14, "2026-01-12T00:00:00Z", "2026-02-08T00:00:00Z",
			[]string{"2026-02-07T23:59:59Z"}},
		{"the longest length", "2026-01-10", 3660, "2026-01-10T12:00:00Z", "2036-01-18T23:59:59Z",
			[]string{"2036-01-18T23:59:59Z"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			applied := at(c.applied)
			base, after, err := ProjectWindowEnds(Record{Label: c.label, Days: c.days, AppliedAt: &applied}, at(c.now))
			if err != nil || !base.Equal(at("2026-01-10T23:59:59Z")) {
				t.Fatalf("base %v, %v", base, err)
			}
			var got []string
			for _, e := range after {
				got = append(got, e.Format(time.RFC3339))
			}
			if !reflect.DeepEqual(got, c.after) {
				t.Errorf("after %v, want %v", got, c.after)
			}
		})
	}
	applied := at("2026-01-10T12:00:00Z")
	for _, c := range []struct {
		rec  Record
		want string
	}{
		{Record{AppliedAt: &applied}, `label "" is not a date`},
		{Record{Label: "last week", AppliedAt: &applied}, `label "last week" is not a date`},
		{Record{Label: "2026-01-10", Days: -7, AppliedAt: &applied}, "window length is -7 days"},
		{Record{Label: "2026-01-10", Days: 3661, AppliedAt: &applied}, "window length is 3661 days, more than 3660"},
	} {
		if _, _, err := ProjectWindowEnds(c.rec, at("2026-03-01T00:00:00Z")); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.rec, err, c.want)
		}
	}
}

// TestProjectVerdictFiles keeps project verdicts in the project's own file:
// owner-only, appended, never through a symlink, and out of the global one.
func TestProjectVerdictFiles(t *testing.T) {
	reports := t.TempDir()
	a, b := "/work/demo-app", "/work/other"
	if vs, err := AllProjectVerdicts(reports, a); err != nil || vs != nil {
		t.Fatalf("missing file: %v, %v", vs, err)
	}
	for _, o := range []string{OutcomeNotYet, OutcomeRemoved} {
		if err := AppendProjectChecks(reports, a, []Verdict{{ID: "aaaaaaaaaaaa", Outcome: o, Project: a}}); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(reports, "coach", "projects", ProjectKey(a))
	path := filepath.Join(dir, "checks.jsonl")
	for p, want := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", p, fi, err)
		}
	}
	all, err := AllProjectVerdicts(reports, a)
	if err != nil || len(all) != 2 || all[0].Outcome != OutcomeNotYet || all[1].Project != a {
		t.Errorf("all %+v, %v", all, err)
	}
	if last, err := LatestProjectVerdicts(reports, a); err != nil || len(last) != 1 || last["aaaaaaaaaaaa"].Outcome != OutcomeRemoved {
		t.Errorf("latest %+v, %v", last, err)
	}
	if vs, err := AllProjectVerdicts(reports, b); err != nil || len(vs) != 0 {
		t.Errorf("another project reads %+v, %v", vs, err)
	}
	if vs, err := AllVerdicts(reports); err != nil || len(vs) != 0 {
		t.Errorf("global readers see %+v, %v", vs, err)
	}

	moved := filepath.Join(reports, "elsewhere")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, path); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(moved)
	if err := AppendProjectChecks(reports, a, []Verdict{{ID: "bbbbbbbbbbbb"}}); err == nil || !strings.Contains(err.Error(), "it is a symlink") {
		t.Errorf("symlink: %v", err)
	}
	if after, _ := os.ReadFile(moved); string(after) != string(before) {
		t.Errorf("wrote through the symlink:\n%s", after)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LatestProjectVerdicts(reports, a); err == nil {
		t.Error("a broken line was read as no verdicts")
	}
	if err := AppendProjectChecks(reports, "", []Verdict{{}}); err == nil || err.Error() != "project is empty" {
		t.Errorf("append to no project: %v", err)
	}
	if _, err := AllProjectVerdicts(reports, ""); err == nil || err.Error() != "project is empty" {
		t.Errorf("read of no project: %v", err)
	}
}
