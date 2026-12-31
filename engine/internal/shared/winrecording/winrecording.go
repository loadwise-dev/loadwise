// Package winrecording lets tests compare against recordings of the JavaScript CLI that were made on Windows when
// they run on another system. Only tests import it.
package winrecording

import (
	"bytes"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// placedPath is a path below one of the placeholders recordings write for a temporary folder. It ends where the
// surrounding text quotes or delimits it, so that other backslashes of a recording stay.
var placedPath = regexp.MustCompile(`<(?:root|ROOT|PARENT|dir|project)>[^"'\n|,]*`)

// HostFlavor is the path flavour of the system the test runs on.
func HostFlavor() nodepath.Flavor {
	if runtime.GOOS == "windows" {
		return nodepath.Win32
	}
	return nodepath.Posix
}

// Paths rewrites the recorded paths for this system. separator is how the text spells a Windows separator: `\` in
// plain text, `\\` inside JSON.
func Paths(recorded, separator string) string {
	if runtime.GOOS == "windows" {
		return recorded
	}
	return slashed(recorded, separator)
}

func slashed(recorded, separator string) string {
	return placedPath.ReplaceAllStringFunc(recorded, func(path string) string {
		return strings.ReplaceAll(path, separator, "/")
	})
}

// Version fills in the version of this build where a recording says <version>, so that a release needs no new
// recordings.
func Version(recorded []byte) []byte {
	var tables struct {
		ToolVersion string `json:"toolVersion"`
	}
	if !data.Section("formats", &tables) || tables.ToolVersion == "" {
		panic("winrecording: finish-data.json names no version; run scripts/go-engine/finish-data.mjs")
	}
	return bytes.ReplaceAll(recorded, []byte("<version>"), []byte(tables.ToolVersion))
}
