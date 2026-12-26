package source

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestPagePathSegmentsKeepsDoubleDotNames(t *testing.T) {
	options := Options{Cwd: "/repo", Path: nodepath.Posix, TempDirs: []string{"/"}}
	for path, want := range map[string][]string{
		"/repo/..profile/email.html": {"..profile", "email.html"},
		"/other/email.html":          {"other", "email.html"},
	} {
		entry := &sitefix.File{Name: "email.html", Absolute: path}
		if got := pagePathSegments(options, entry); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
}
