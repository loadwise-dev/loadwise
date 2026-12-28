package lwconfig

import "testing"

// The schema of the config describes the same names (projectRelativeFolder).
func TestRelativeFolderNames(t *testing.T) {
	for name, want := range map[string]string{
		"src/domain": "src/domain", "./src/http/": "src/http", `src\http`: "src/http", ".": ".", "./.": ".",
		"src\n": "src\n", "src\n/child": "src\n/child",
	} {
		if got, err := relativeName(name, true); err != nil || got != want {
			t.Errorf("%q: got %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"", "/", "/outside", "C:/outside", "../outside", "src//child", "src//", "src\n/", "src\r/", "src\u2028/"} {
		if got, err := relativeName(name, true); err == nil {
			t.Errorf("%q is accepted as %q", name, got)
		}
	}
}
