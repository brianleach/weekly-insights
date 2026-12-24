package window

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestProjects groups paths in a synthetic tree. Paths and wants are relative
// to it, ~ is the home, and a dir ending in = is made as a file.
func TestProjects(t *testing.T) {
	for _, c := range []struct {
		name              string
		dirs              []string
		paths             []string
		projects, outside []string
	}{
		{"empty, relative and the root are never projects", nil,
			[]string{"", "work/app", "/"}, nil, []string{"/", "work/app", "."}},
		{"the home, above it and the config directory are never projects", nil,
			[]string{"~", "~/..", "~/.claude"}, nil, []string{"~/..", "~", "~/.claude"}},
		{"one session in the home swallows nothing", nil,
			[]string{"~", "~/work/a", "~/work/b"}, []string{"~/work/a", "~/work/b"}, []string{"~"}},
		{"a .git in the home or above it is not a repository", []string{"~/.git", "~/../.git"},
			[]string{"~/work/a", "~/work/b"}, []string{"~/work/a", "~/work/b"}, nil},
		{"the outermost .git wins", []string{"~/a/.git", "~/a/vendor/b/.git"},
			[]string{"~/a/vendor/b/c", "~/a/web/"}, []string{"~/a"}, nil},
		{"it wins with no session above the inner one", []string{"~/a/.git", "~/a/vendor/b/.git"},
			[]string{"~/a/vendor/b/c"}, []string{"~/a"}, nil},
		{"a worktree beside its repository is its own project", []string{"~/a/.git", "~/a-tree/.git="},
			[]string{"~/a", "~/a-tree/web"}, []string{"~/a", "~/a-tree"}, nil},
		{"a deleted worktree inside a repository counts toward it", []string{"~/a/.git"},
			[]string{"~/a/trees/gone"}, []string{"~/a"}, nil},
		{"without .git the shortest recorded path takes in the rest", nil,
			[]string{"~/n/x/y", "~/n/x", "~/n", "~/n-other"}, []string{"~/n", "~/n-other"}, nil},
		{"without .git and with no recorded parent each stands alone", nil,
			[]string{"~/n/x", "~/n/y"}, []string{"~/n/x", "~/n/y"}, nil},
		{"a directory of repositories takes in nothing", []string{"~/w/a/.git"},
			[]string{"~/w", "~/w/a", "~/w/notes/drafts"}, []string{"~/w/a", "~/w/notes/drafts"}, []string{"~/w"}},
		{"the search for .git stops before the config directory", []string{"~/.claude/.git"},
			[]string{"~/.claude/x"}, []string{"~/.claude/x"}, nil},
		{"a config directory inside a repository does not nest projects", []string{"~/a/.git"},
			[]string{"~/a", "~/a/cfg", "~/a/cfg/x"}, []string{"~/a"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			top := t.TempDir()
			home := filepath.Join(top, "home")
			abs := func(in []string) []string {
				var out []string
				for _, p := range in {
					if p == "~/.." {
						p = top
					}
					out = append(out, strings.Replace(p, "~", home, 1))
				}
				return out
			}
			if err := os.MkdirAll(home, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, d := range abs(c.dirs) {
				file, isFile := strings.CutSuffix(d, "=")
				if isFile {
					d = filepath.Dir(file)
				}
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
				if isFile {
					if err := os.WriteFile(file, nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			projects, outside := Projects(abs(c.paths), []string{home},
				[]string{filepath.Join(home, ".claude"), filepath.Join(home, "a", "cfg")})
			if want := abs(c.projects); !equal(projects, want) {
				t.Errorf("projects %v, want %v", projects, want)
			}
			if want := abs(c.outside); !equal(sorted(outside), sorted(want)) {
				t.Errorf("outside %v, want %v", outside, want)
			}
			for _, a := range projects {
				for _, b := range projects {
					if a != b && under(a, b) {
						t.Errorf("%s contains %s", b, a)
					}
				}
			}
		})
	}
}

// TestProjectsNoHome ends its search at the filesystem root when no home is
// given.
func TestProjectsNoHome(t *testing.T) {
	projects, outside := Projects([]string{"/", "/none/such"}, nil, nil)
	if !equal(projects, []string{"/none/such"}) || !equal(outside, []string{"/"}) {
		t.Errorf("projects %v, outside %v", projects, outside)
	}
}

// TestLoadedSelectsWithoutReading selects two windows after the metadata and
// the transcripts are gone, with the results Select gave before.
func TestLoadedSelectsWithoutReading(t *testing.T) {
	p := newStore(t,
		meta("now", "/work/demo-app", windowEnd.Add(-time.Hour)),
		meta("before", "/work/demo-app", windowEnd.AddDate(0, 0, -8)),
		meta("other", "/work/other", windowEnd.Add(-time.Hour)),
	)
	l, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	options := []Options{
		{End: windowEnd},
		{End: windowEnd, Project: "/work/demo-app"},
		{End: windowEnd.AddDate(0, 0, -7), Project: "/work/demo-app"},
	}
	var want [][]string
	for _, o := range options {
		r, err := Select(p, o)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, sessionIDs(r.Substantive))
	}
	if len(want[0]) != 2 || len(want[1]) != 1 || len(want[2]) != 1 {
		t.Fatalf("fixture selects %v", want)
	}
	for _, dir := range []string{p.SessionMeta(), p.Transcripts()} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	for i, o := range options {
		if got := sessionIDs(l.Select(o).Substantive); !equal(got, want[i]) {
			t.Errorf("window %d: %v, want %v", i, got, want[i])
		}
	}
}
