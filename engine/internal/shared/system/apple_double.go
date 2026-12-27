package system

import (
	"path/filepath"
	"strings"
)

// AppleDoubleMagic opens the companion file macOS writes, under the name `._<file>`, to hold a file's metadata on a
// volume that cannot store it. It keeps the extension of its file but is never source.
const AppleDoubleMagic = "\x00\x05\x16\x07"

// HasAppleDoubleName reports whether a file is named as such a companion. The name alone does not show that it is one:
// its content must open with AppleDoubleMagic.
func HasAppleDoubleName(path string) bool {
	return strings.HasPrefix(filepath.Base(path), "._")
}
