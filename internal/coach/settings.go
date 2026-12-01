package coach

import "errors"

// addAllow is the settings.json target, which is not supported yet: a
// settings proposal is refused before anything is read or written.
func addAllow(_ []byte, _ string) ([]byte, string, error) {
	return nil, "", errors.New("the settings.json target is not supported yet")
}
