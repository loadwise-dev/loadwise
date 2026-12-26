// Package syntaxops is the `syntax` scan kind: the parser, binder and checker questions the Node side asks about texts
// it holds (lib/shared/system/syntax-engine.ts). One request carries a list of operations and gets one answer each.
package syntaxops

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func init() {
	engine.RegisterScanKind(engine.ScanKind{Name: "syntax", Handler: run})
	engine.RegisterSyntaxCacheRelease(releaseRun)
}

var operations = map[string]func(json.RawMessage) (any, error){
	"anchors":          operation(anchors),
	"combineBindings":  operation(combineBindings),
	"diagnostics":      operation(diagnose),
	"fileStyle":        operation(fileStyle),
	"formatSiblings":   operation(formatSiblings),
	"importBlock":      operation(importBlock),
	"importedCalls":    operation(importedCalls),
	"mergeImports":     operation(mergeImports),
	"projectErrors":    operation(projectErrors),
	"reviewDirectives": operation(reviewDirectives),
	"scopes":           operation(scopes),
	"tsconfig":         operation(tsconfig),
	"types":            operation(types),
}

// operation decodes an operation's own input before running it.
func operation[Input any](handle func(Input) (any, error)) func(json.RawMessage) (any, error) {
	return func(raw json.RawMessage) (any, error) {
		var input Input
		if err := json.Unmarshal(raw, &input); err != nil {
			return nil, err
		}
		return handle(input)
	}
}

type answer struct {
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

func run(_ *engine.KindRun, payload json.RawMessage) (any, error) {
	var input struct {
		Ops []json.RawMessage `json:"ops"`
	}
	if err := json.Unmarshal(payload, &input); err != nil {
		return nil, err
	}
	answers := make([]answer, len(input.Ops))
	for index, raw := range input.Ops {
		answers[index] = runOperation(raw)
	}
	return map[string]any{"answers": answers}, nil
}

// runOperation keeps one operation's failure, a panic included, from failing the others.
func runOperation(raw json.RawMessage) (result answer) {
	var head struct {
		Op string `json:"op"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return answer{Error: err.Error()}
	}
	handle, known := operations[head.Op]
	if !known {
		return answer{Error: fmt.Sprintf("unknown syntax operation %q", head.Op)}
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			result = answer{Error: fmt.Sprintf("the Go engine failed on %s: %v", head.Op, recovered)}
		}
	}()
	value, err := handle(raw)
	if err != nil {
		return answer{Error: err.Error()}
	}
	return answer{Result: value}
}

// parse is ts.createSourceFile(name, text, ScriptTarget.Latest): the kind comes from the name, TypeScript for an
// unknown one.
func parse(name, text string) *ast.SourceFile {
	fileName := tspath.GetNormalizedAbsolutePath(tspath.NormalizeSlashes(name), "/")
	kind := core.GetScriptKindFromFileName(strings.ToLower(fileName))
	if kind == core.ScriptKindUnknown {
		kind = core.ScriptKindTS
	}
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, text, kind)
}
