package window

import (
	"os"
	"path/filepath"
	"slices"
)

// Projects groups recorded session paths into project directories, and
// returns them with the paths that belong to none, both cleaned and sorted.
// No returned project contains another, so the sessions under each, as
// Options.Project selects them, are counted once.
//
// The outermost directory at or above a path that holds a .git entry is its
// project. A path with none counts toward the shortest such recorded path
// containing it, or stands alone, unless it contains a project found by .git:
// a directory of repositories would otherwise swallow them all.
//
// The filesystem root, homes and everything above them, and claudeDirs are
// never projects, and the search for .git stops before them. Each list may
// name one directory twice, as given and with its symlinks resolved, since
// recorded paths can use either spelling. No file in a project is opened.
func Projects(paths, homes, claudeDirs []string) (projects, outside []string) {
	never := func(dir string) bool {
		return !filepath.IsAbs(dir) || filepath.Dir(dir) == dir ||
			slices.ContainsFunc(homes, func(h string) bool { return under(h, dir) }) ||
			slices.ContainsFunc(claudeDirs, func(c string) bool { return filepath.Clean(c) == dir })
	}
	var all []string
	for _, p := range paths {
		all = append(all, filepath.Clean(p))
	}
	slices.Sort(all)
	all = slices.Compact(all)

	var repos, plain []string
	for _, p := range all {
		root := ""
		for dir := p; !never(dir); dir = filepath.Dir(dir) {
			if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
				root = dir
			}
		}
		switch {
		case root != "":
			repos = append(repos, root)
		case !never(p):
			plain = append(plain, p)
		}
	}
	found := repos
	for _, p := range plain {
		if !slices.ContainsFunc(repos, func(r string) bool { return under(r, p) }) {
			found = append(found, p)
		}
	}
	// A directory sorts before everything inside it, so what an earlier
	// project contains is dropped here: a plain path under a shorter one, and
	// a path in a Claude config directory that sits inside a repository.
	slices.Sort(found)
	for _, f := range found {
		if !within(f, projects) {
			projects = append(projects, f)
		}
	}
	for _, p := range all {
		if !within(p, projects) {
			outside = append(outside, p)
		}
	}
	return projects, outside
}

// within reports whether path is one of dirs or inside one.
func within(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(d string) bool { return under(path, d) })
}
