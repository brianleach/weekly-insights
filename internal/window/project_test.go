package window

import (
	"sort"
	"testing"
	"time"
)

// TestSelectProject keeps the sessions in a project directory and under it,
// by whole path segments, and counts the rest; the zero value keeps all.
func TestSelectProject(t *testing.T) {
	at := windowEnd.Add(-time.Hour)
	p := newStore(t,
		meta("in-dir", "/work/demo-app", at),
		meta("in-sub", "/work/demo-app/web/", at),
		meta("prefix", "/work/demo-app-other", at),
		meta("elsewhere", "/work/other", at),
	)
	r, err := Select(p, Options{End: windowEnd, Project: "/work/demo-app/"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(r.Kept), []string{"in-dir", "in-sub"}; !equal(sorted(got), want) {
		t.Errorf("kept %v, want %v", got, want)
	}
	if got := sessionIDs(r.Substantive); !equal(sorted(got), []string{"in-dir", "in-sub"}) {
		t.Errorf("substantive %v", got)
	}
	if r.OtherProject != 2 || len(r.All) != 4 {
		t.Errorf("OtherProject %d, All %d", r.OtherProject, len(r.All))
	}

	all, err := Select(p, Options{End: windowEnd})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Kept) != 4 || len(all.Substantive) != 4 || all.OtherProject != 0 {
		t.Errorf("zero Project: kept %d, substantive %d, other %d", len(all.Kept), len(all.Substantive), all.OtherProject)
	}
}

func TestUnder(t *testing.T) {
	for _, c := range []struct {
		path, dir string
		want      bool
	}{
		{"/work/app", "/work/app", true},
		{"/work/app/x/y", "/work/app", true},
		{"/work/app/../app/x", "/work/app", true},
		{"/work/app-x", "/work/app", false},
		{"/work", "/work/app", false},
		{"", "/work/app", false},
	} {
		if got := under(c.path, c.dir); got != c.want {
			t.Errorf("under(%q, %q) = %v, want %v", c.path, c.dir, got, c.want)
		}
	}
}

func sorted(s []string) []string {
	out := append([]string{}, s...)
	sort.Strings(out)
	return out
}
