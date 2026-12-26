package secfiles

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The expected extensions are those of Node's path.extname.
func TestNodeExtension(t *testing.T) {
	for baseName, want := range map[string]string{
		"a.png": ".png", "..png": ".png", "...png": ".png", ".png": "", "..": "", "...": ".", "a.": ".", "a": "", ".a.b": ".b",
	} {
		if got := nodeExtension(baseName); got != want {
			t.Errorf("nodeExtension(%q) = %q, want %q", baseName, got, want)
		}
	}
}

// Node writes one U+FFFD for each cut-off character and each bad byte, which moves the columns after them.
func TestScannedFileIsDecodedAsNodeDecodesIt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("a\xf0\x9f\x98b\xe2\x82\xff\xffc"), 0o600); err != nil {
		t.Fatal(err)
	}
	text, ok := readScannedFile(filepath.ToSlash(file), func(string) {}, "")
	if want := "a\uFFFDb\uFFFD\uFFFD\uFFFDc"; !ok || text != want {
		t.Errorf("read %q %v, want %q", text, ok, want)
	}
}

// The expected places are the output of the TypeScript check for the same text.
func TestComposeServiceImages(t *testing.T) {
	const value = "Zq8vK2mN7pR4tW9xY3bC6dF1gH5jL0sA"
	text := "services:\n  db:\n    environment:\n      POSTGRES_PASSWORD: " + value + "\n    image: postgres:16\n    environment: { DB_PASSWORD: " + value + " }\n" +
		"  web:\n    image: web\n    environment:\n      DB_PASSWORD: " + value + "\n# note\n" +
		"  cache:\n    environment:\n      REDIS_PASSWORD: " + value + "\n    image: redis\n"
	got := []string{}
	for _, finding := range CheckCompose(text, "docker-compose.yml") {
		got = append(got, fmt.Sprintf("%d:%d %s", finding.Line(), finding.Column(), finding.String("contextualReason")))
	}
	const local = "Credentials of a local datastore container."
	if want := []string{"4:7 " + local, "6:5 " + local, "10:7 ", "14:7 " + local}; !slices.Equal(got, want) {
		t.Errorf("want %q\ngot  %q", want, got)
	}
}

// Each environment header read its whole service again: more than a minute for these files.
func TestLargeComposeServiceIsReadOnce(t *testing.T) {
	for _, header := range []string{"environment:\n", "environment: {}\n"} {
		start := time.Now()
		CheckCompose(strings.Repeat(header, 40_000), "compose.yml")
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("%q took %v", header, elapsed)
		}
	}
}
