package corejsonworking

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestWin32RootLength(t *testing.T) {
	cases := map[string]int{
		`C:\x`:               3,
		`c:/x`:               3,
		`\x`:                 1,
		`/x`:                 1,
		`//server`:           1,
		`//server/share`:     14,
		`//server/share/x`:   15,
		`\\server\share\x\y`: 15,
		`//server//share/x`:  16,
	}
	for path, want := range cases {
		if got := win32RootLength(path); got != want {
			t.Errorf("win32RootLength(%q) = %d, want %d", path, got, want)
		}
	}
}

func TestIsWin32Absolute(t *testing.T) {
	cases := map[string]bool{
		``:      false,
		`/x`:    true,
		`\x`:    true,
		`C:\x`:  true,
		`c:/x`:  true,
		`C:`:    false,
		`C:x`:   false,
		`1:\x`:  false,
		`x/y`:   false,
		`./x/y`: false,
	}
	for path, want := range cases {
		if got := isWin32Absolute(path); got != want {
			t.Errorf("isWin32Absolute(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestAbsolutePathKey(t *testing.T) {
	cases := map[string]bool{
		`s:/etc/app.json`:  true,
		`s:C:\app.json`:    true,
		`s:\app.json`:      false,
		`s:app.json`:       false,
		`n:/etc/app.json`:  false,
		`s:`:               false,
		`s://server/share`: true,
	}
	for key, want := range cases {
		if got := absolutePathKey(key); got != want {
			t.Errorf("absolutePathKey(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestMatchingWritePath(t *testing.T) {
	writeKeys := jskit.NewSet("s:file", "s:/data/file")
	for _, example := range []struct {
		readKeys                 []string
		changed, matches, stable bool
	}{
		{[]string{"s:other"}, false, false, false},
		{[]string{"s:file"}, false, true, true},
		{[]string{"s:file"}, true, true, false},
		{[]string{"s:file", "s:/data/file"}, true, true, true},
	} {
		matches, stable := matchingWritePath(jskit.NewSet(example.readKeys...), writeKeys, example.changed)
		if matches != example.matches || stable != example.stable {
			t.Errorf("read %q, changed=%t, got matches=%t, stable=%t", example.readKeys, example.changed, matches, stable)
		}
	}
}

func TestHasTransientName(t *testing.T) {
	cases := []struct {
		texts []string
		want  bool
	}{
		{[]string{"cachePath"}, true},
		{[]string{"TMP_DIR"}, true},
		{[]string{"tmpDir"}, true},
		{[]string{"settingsPath", "path.join(os.tmpdir(), 'x')"}, true},
		{[]string{"settingsPath"}, false},
		{[]string{"template"}, false},
		{[]string{"cachedir"}, false},
		{[]string{}, false},
	}
	for _, test := range cases {
		if got := hasTransientName(test.texts); got != test.want {
			t.Errorf("hasTransientName(%q) = %v, want %v", test.texts, got, test.want)
		}
	}
}
