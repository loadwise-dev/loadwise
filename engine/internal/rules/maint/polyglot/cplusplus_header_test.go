package polyglot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A header the request names as C++ is parsed as C++, and one it does not stays C, whatever their shared extension.
func TestCPlusPlusHeadersAreParsedAsCPlusPlus(t *testing.T) {
	packageRoot, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	if resolveAstGrepBinary(packageRoot) == "" {
		t.Skip("ast-grep is not installed")
	}
	root := t.TempDir()
	deep := "int run(int a) { if (a) { if (a) { if (a) { if (a) { if (a) { if (a) { return 1; } } } } } } return 0; }\n"
	for name, source := range map[string]string{
		// C lets a member be named `class`, which C++ rejects.
		"list.h": "struct node { int class; };\n" + deep,
		"box.h":  "namespace app {\nclass Box {\n public:\n  " + deep + "};\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := Analyze(Request{Root: root, Files: []string{"box.h", "list.h"}, PackageRoot: packageRoot,
		HeaderLanguages: map[string]string{"box.h": "C++"}})
	if err != nil {
		t.Fatal(err)
	}
	var analysis struct {
		Findings       []finding
		LanguageCounts map[string]int
		Unparsable     []unparsableFile
	}
	if err := json.Unmarshal(result.Analysis, &analysis); err != nil {
		t.Fatal(err)
	}
	found := []string{}
	for _, finding := range analysis.Findings {
		found = append(found, finding.File+" "+finding.RuleID)
	}
	if len(analysis.Unparsable) != 0 || analysis.LanguageCounts["C"] != 1 || analysis.LanguageCounts["C++"] != 1 {
		t.Fatalf("analysis = %s", result.Analysis)
	}
	if got := strings.Join(found, ", "); got != "box.h deep-control-flow, list.h deep-control-flow" {
		t.Errorf("findings = %s", got)
	}
}
