package fix

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/polyglot"
)

func TestPythonPreview(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if polyglot.Binary(packageRoot) == "" {
		t.Skip("ast-grep is not installed")
	}
	const known = "def service():\n    breakpoint()\n"
	for name, sample := range map[string]struct {
		source       string
		line, column int
		timeout      time.Duration
		hash         string
		expected     string
		failure      string
	}{
		"one call": {source: "# crème 😀\r\n\r\ndef service():\r\n    breakpoint() # retain\r\n", line: 4, column: 5,
			expected: `"edit":{"startByte":37,"endByte":49,"startUtf16":34,"endUtf16":46,"before":"breakpoint()","after":"pass"}`},
		"a changed file":  {source: known, line: 2, column: 5, hash: strings.Repeat("a", 64), failure: "saved source hash no longer matches"},
		"another line":    {source: known, line: 1, column: 5, failure: "no longer identifies one standalone"},
		"broken syntax":   {source: "def broken(:\n    breakpoint()\n", line: 2, column: 5, failure: "just a standalone breakpoint()"},
		"two calls":       {source: known + "    breakpoint()\n", line: 2, column: 5, failure: "just a standalone breakpoint()"},
		"a wildcard name": {source: "from hooks import *\n" + known, line: 3, column: 5, failure: "just a standalone breakpoint()"},
		"a slow parser":   {source: known, line: 2, column: 5, timeout: time.Nanosecond, failure: "did not validate the preview"},
	} {
		t.Run(name, func(t *testing.T) {
			if sample.timeout > 0 {
				defer func(before time.Duration) { previewParserTimeout = before }(previewParserTimeout)
				previewParserTimeout = sample.timeout
			}
			root := realFolder(t)
			file := put(t, sample.source, root, "service.py")
			hash := sample.hash
			if hash == "" {
				hash = hashOf([]byte(sample.source))
			}
			finding := manualFinding("1", debuggerRule, "service.py", sample.line)
			finding.Set("column", float64(sample.column))
			var stdout, stderr bytes.Buffer
			session := &Session{Cwd: root, PackageRoot: packageRoot, Stdout: &stdout, Stderr: &stderr}
			err := session.pythonPreview(finding, &command{scope: Scope{Directory: root}, json: true, pythonPreviewHash: hash})
			if sample.failure != "" {
				if err == nil || !strings.Contains(err.Error(), sample.failure) || stdout.Len() > 0 {
					t.Errorf("error %v, stdout %q", err, stdout.String())
				}
			} else if err != nil || !strings.Contains(stdout.String(), sample.expected) {
				t.Errorf("error %v, stdout %q", err, stdout.String())
			}
			if contents, _ := os.ReadFile(file); string(contents) != sample.source {
				t.Errorf("the preview changed the file: %q", contents)
			}
		})
	}
}

// The parser itself: its answer for a valid source, a source it cannot parse and one it has no time for.
func TestPreviewParser(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	binary := polyglot.Binary(packageRoot)
	if binary == "" {
		t.Skip("ast-grep is not installed")
	}
	config := filepath.Join(packageRoot, "polyglot", "maintainability", "sgconfig.yml")
	matches, err := parsePreview(binary, config, []byte("def service():\n    breakpoint()\n"))
	if err != nil || len(matchesOf(matches, "preview-call")) != 1 {
		t.Errorf("valid: %d matches, %v", len(matches), err)
	}
	if _, err := parsePreview(binary, config, []byte("def service():\n    breakpoint()\n)))\n")); err == nil || !strings.Contains(err.Error(), "rejected the preview shape") {
		t.Errorf("invalid: %v", err)
	}
	if _, err := parsePreview(binary, filepath.Join(packageRoot, "missing.yml"), []byte("pass\n")); err == nil {
		t.Error("a missing config was accepted")
	}
}
