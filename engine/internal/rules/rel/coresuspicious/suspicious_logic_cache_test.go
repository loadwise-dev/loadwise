package coresuspicious

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSuspiciousLogicCachesOnlyStableCleanFunctions(t *testing.T) {
	const filename = "score.js"
	var source strings.Builder
	source.WriteString("let score = 0; if (score = 1) score++;\n")
	for _, example := range []struct{ name, statement string }{
		{"clean", "if (input < 1) return score;"},
		{"nested", "function inner() { if (input = 1) return score; }"},
		{"loop", "for (let i = 0; i < input; i++) score++;"},
		{"comparison", "return input === NaN;"},
		{"switchType", "switch (typeof input) { case 'strnig': return score; }"},
		{"unreachable", "return input; score++;"},
	} {
		source.WriteString("export function " + example.name + "(input) {\n")
		source.WriteString(strings.Repeat("  score += input;\n", 20))
		source.WriteString(example.statement + "\n}\n")
	}
	source.WriteString("if (score = 2) score--;\n")
	project := testprogram.New(t, map[string]string{filename: source.String()})
	file := project.File(t, filename)
	index := functioncache.New(nil)
	context := rule.NewContext(&rule.Scan{Functions: index}, project.Engine, file, "rel")
	disabled := &core.CompilerOptions{CheckJs: core.TSTrue, AllowUnreachableCode: core.TSFalse}
	if found := checkSuspiciousLogic(context, filename, disabled); len(found) != 3 {
		t.Fatalf("expected two outer assignments and one nested assignment, got %d", len(found))
	}
	saved := index.Encode()
	reloaded := functioncache.New(saved)
	tsx.ForEachChild(file.AsNode(), func(node *ast.Node) {
		if node.Kind == ast.KindFunctionDeclaration {
			name := node.Name().Text()
			if cached := reloaded.Unchanged(file, node, functioncache.NoSuspiciousLogic); cached != (name == "clean") {
				t.Errorf("%s cached = %v", name, cached)
			}
		}
	})

	for _, example := range []struct {
		name   string
		text   string
		expect int
	}{
		{"new compiler options", source.String(), 6},
		{"changed sibling", source.String() + "if (score = 3) score++;\n", 7},
		{"same length edit", strings.Replace(source.String(), "input < 1", "input = 1", 1), 7},
	} {
		t.Run(example.name, func(t *testing.T) {
			current := testprogram.New(t, map[string]string{filename: example.text})
			currentFile := current.File(t, filename)
			enabled := &core.CompilerOptions{CheckJs: core.TSFalse, AllowUnreachableCode: core.TSTrue}
			run := func(scan *rule.Scan) []byte {
				context := rule.NewContext(scan, current.Engine, currentFile, "rel")
				found := checkSuspiciousLogic(context, filename, enabled)
				if len(found) != example.expect {
					t.Errorf("expected %d findings, got %d", example.expect, len(found))
				}
				encoded, err := json.Marshal(found)
				if err != nil {
					t.Fatal(err)
				}
				return encoded
			}
			warm := run(&rule.Scan{Functions: functioncache.New(saved)})
			if cold := run(nil); !bytes.Equal(cold, warm) {
				t.Errorf("cached findings %s differ from uncached %s", warm, cold)
			}
		})
	}
}
