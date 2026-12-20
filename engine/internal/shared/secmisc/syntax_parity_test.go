package secmisc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The syntax-only helpers (no checker) are compared with the TypeScript implementation: testdata/expected.txt holds the
// lines the compiled lib/ functions print for testdata/sources.ts and sources.js, one `<file> <start> <label> <json>`
// per call. Regenerate it by running the compiled TypeScript over the same sources.

func jsonOf(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(buffer.String(), "\n")
}

func textPointer(file *ast.SourceFile, node *ast.Node) any {
	if node == nil {
		return nil
	}
	return tsx.Text(file, node)
}

type chainText struct {
	Root any      `json:"root"`
	Path []string `json:"path"`
}

func chainOf(file *ast.SourceFile, chain *memberChainResult) any {
	if chain == nil {
		return nil
	}
	return chainText{Root: textPointer(file, chain.Root), Path: chain.Path}
}

func optionalString(value string, ok bool) any {
	if !ok {
		return nil
	}
	return value
}

func entriesOf(file *ast.SourceFile, entries *jskit.Map[string, *ast.Node]) any {
	if entries == nil {
		return nil
	}
	pairs := [][]any{}
	for _, key := range entries.Keys() {
		value, _ := entries.Get(key)
		pairs = append(pairs, []any{key, textPointer(file, value)})
	}
	return pairs
}

func syntaxLines(t *testing.T, name string, kind core.ScriptKind) []string {
	source, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	fileName := "/" + name
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, string(source), kind)
	var lines []string
	emit := func(node *ast.Node, label string, value any) {
		lines = append(lines, fmt.Sprintf("%s %d %s %s", name, tsx.Start(file, node), label, jsonOf(value)))
	}
	isRoot := func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == "req" }
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			emitCall(file, node, emit)
		}
		if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
			chain := MemberChain(node)
			emit(node, "memberChain", chainOf(file, chain))
			if chain != nil && tsx.Text(file, chain.Root) == "req" {
				emit(node, "passesChainOwner", PassesChainOwner(file.AsNode(), *chain, isRoot))
			}
		}
		if ast.IsIdentifier(node) || ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node) {
			text, ok := NameText(node)
			emit(node, "nameText", optionalString(text, ok))
		}
	})
	return lines
}

func emitCall(file *ast.SourceFile, node *ast.Node, emit func(*ast.Node, string, any)) {
	name, ok := CalleeName(node)
	emit(node, "calleeName", optionalString(name, ok))
	name, ok = MethodName(node)
	emit(node, "methodName", optionalString(name, ok))
	emit(node, "receiverOf", textPointer(file, ReceiverOf(node)))
	for _, method := range []string{"redirect", "send", "then"} {
		var found any
		if methodCall := RequestTargetHelpersMethodCall(node, method); methodCall != nil {
			found = struct {
				Call     any `json:"call"`
				Receiver any `json:"receiver"`
			}{textPointer(file, methodCall.Call), textPointer(file, methodCall.Receiver)}
		}
		emit(node, "methodCall:"+method, found)
	}
	if callee := tsx.Unreparse(node.Expression()); ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee) {
		emit(node, "responseReceiver", IsResponseReceiver(callee.Expression()))
	}
	for _, wrappers := range []bool{false, true} {
		chained := [][]any{}
		for _, entry := range ChainedCalls(node, wrappers) {
			chained = append(chained, []any{entry.Name, tsx.Start(file, entry.Call)})
		}
		emit(node, fmt.Sprintf("chained:%t", wrappers), chained)
	}
	scope := ScopeOf(node)
	emit(node, "scopeOf", fmt.Sprintf("%s@%d", strings.TrimPrefix(scope.Kind.String(), "Kind"), tsx.Start(file, scope)))
	computedKey := func(name *ast.Node, _ *checker.Checker) (string, bool) {
		if ast.IsPropertyAccessExpression(name) {
			return name.Name().Text(), true
		}
		return "", false
	}
	for index, argument := range tsx.Arguments(node) {
		prefix := fmt.Sprintf("arg%d:", index)
		emit(node, prefix+"memberChain", chainOf(file, MemberChain(argument)))
		for _, property := range []string{"url", "frozen", "host", "computed"} {
			emit(node, prefix+"propertyValue:"+property, textPointer(file, PropertyValue(argument, property)))
		}
		emit(node, prefix+"objectEntries", entriesOf(file, ObjectEntries(argument, nil, nil)))
		syntax := &FilterSyntax{FieldKeys: jskit.NewSet[string](), ComputedKey: computedKey}
		emit(node, prefix+"objectEntriesComputed", entriesOf(file, ObjectEntries(argument, nil, syntax)))
	}
}

func TestSyntaxHelpersMatchTypeScript(t *testing.T) {
	expectedBytes, err := os.ReadFile("testdata/expected.txt")
	if err != nil {
		t.Fatal(err)
	}
	expected := strings.Split(strings.TrimSuffix(string(expectedBytes), "\n"), "\n")
	actual := append(syntaxLines(t, "sources.ts", core.ScriptKindTS), syntaxLines(t, "sources.js", core.ScriptKindJS)...)
	mismatches := 0
	for index := 0; index < len(expected) || index < len(actual); index++ {
		var want, got string
		if index < len(expected) {
			want = expected[index]
		}
		if index < len(actual) {
			got = actual[index]
		}
		if want != got {
			mismatches++
			if mismatches <= 15 {
				t.Errorf("line %d\n  want %s\n  got  %s", index+1, want, got)
			}
		}
	}
	if mismatches > 15 {
		t.Errorf("%d lines differ in total", mismatches)
	}
}
