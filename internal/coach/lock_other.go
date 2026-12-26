//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package coach

import "os"

// tryLock locks nothing: no release is built for a system without flock.
func tryLock(*os.File) (bool, error) { return true, nil }
