package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestReactImportIsUsedWhenBabelCompilesClassicJsx(t *testing.T) {
	text := "import React from 'react';\nexport const View = () => <div />;\n"
	resolve := model.ModuleResolver{
		Resolve:    func(string, string, *ast.Node, func(model.UnscannedLocation)) (string, bool) { return "", false },
		OptionsFor: func(string) *core.CompilerOptions { return &core.CompilerOptions{Jsx: core.JsxEmitReactJSX} },
	}
	for _, testCase := range []struct {
		runtime string
		want    int
	}{{"classic", 0}, {"automatic", 1}} {
		files := vfstest.FromMap(map[string]string{
			"/r/babel.config.js": "module.exports = { presets: [['@babel/preset-react', { runtime: '" + testCase.runtime + "' }]] };",
			"/r/view.tsx":        text,
		}, true)
		_, analyzed := AnalyzeSource(files, SourceInput{Root: "/r", File: "view.tsx", Text: &text}, resolve, model.AnalysisOptions{
			NeedsReactInScope: (&maintanalysis.BabelJsx{}).RequiresReactInScope,
		})
		got := 0
		for _, finding := range analyzed.Findings {
			if finding.RuleID() == "unused-import" {
				got++
			}
		}
		if got != testCase.want {
			t.Errorf("%s runtime: %d unused imports, want %d", testCase.runtime, got, testCase.want)
		}
	}
}
