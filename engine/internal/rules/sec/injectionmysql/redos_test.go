package injectionmysql

import (
	"encoding/json"
	"os"
	"testing"
)

// redosPattern is one case of testdata/redos_patterns.json: the pattern, its flags and what isCatastrophicPattern of
// lib/security/injection/redos.ts answered (recorded from the TypeScript).
type redosPattern struct {
	Source   string `json:"s"`
	Flags    string `json:"f"`
	Expected bool   `json:"e"`
}

func checkRedosPatterns(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var patterns []redosPattern
	if err := json.Unmarshal(data, &patterns); err != nil {
		t.Fatal(err)
	}
	for _, pattern := range patterns {
		if actual := backtrackingKind(pattern.Source, pattern.Flags) != ""; actual != pattern.Expected {
			t.Errorf("/%s/%s: got %v, the TypeScript says %v", pattern.Source, pattern.Flags, actual, pattern.Expected)
		}
	}
}

func TestBacktrackingKindMatchesTypeScript(t *testing.T) {
	checkRedosPatterns(t, "testdata/redos_patterns.json")
}

// TestBacktrackingKindLargeCorpus runs the recorded answers of a larger generated corpus when LOADWISE_REDOS_PATTERNS
// names it.
func TestBacktrackingKindLargeCorpus(t *testing.T) {
	path := os.Getenv("LOADWISE_REDOS_PATTERNS")
	if path == "" {
		t.Skip("LOADWISE_REDOS_PATTERNS is not set")
	}
	checkRedosPatterns(t, path)
}
