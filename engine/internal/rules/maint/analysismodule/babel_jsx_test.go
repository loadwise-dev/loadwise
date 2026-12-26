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

func TestFactoryOfOnePackageLeavesItsNeighboursAlone(t *testing.T) {
	files := vfstest.FromMap(map[string]string{
		"/r/package.json":     `{"dependencies":{"@tarojs/taro":"1.3.4"}}`,
		"/r/.babelrc":         `{"plugins":[["transform-react-jsx",{"pragma":"h"}]]}`,
		"/r/web/package.json": `{"dependencies":{"react":"18"}}`,
		"/r/web/view.jsx":     "",
	}, true)
	if factory := (&maintanalysis.BabelJsx{}).ConfiguredFactory(files, "/r/web/view.jsx"); factory != "" {
		t.Errorf("factory %q crossed a package boundary", factory)
	}
}

func TestFactoryImportIsUsedWhenTheBuildCompilesJsxToIt(t *testing.T) {
	resolve := model.ModuleResolver{
		Resolve:    func(string, string, *ast.Node, func(model.UnscannedLocation)) (string, bool) { return "", false },
		OptionsFor: func(string) *core.CompilerOptions { return nil },
	}
	const pragma = "module.exports = { plugins: [['@babel/transform-react-jsx', { pragma: 'h' }]] };"
	for _, testCase := range []struct {
		label, config, content, imported string
		want                             int
	}{
		{"babel pragma", "/r/babel.config.js", pragma, "import { h } from 'preact';", 0},
		{"no pragma", "/r/babel.config.js", "module.exports = {};", "import { h } from 'preact';", 1},
		{"Taro 1", "/r/package.json", `{"dependencies":{"@tarojs/taro":"1.3.4"}}`, "import Taro from '@tarojs/taro';", 0},
		{"another plugin's pragma", "/r/babel.config.js", "module.exports = { plugins: [['some-css', { pragma: 'h' }]] };", "import { h } from 'preact';", 1},
		{"React left beside a pragma", "/r/babel.config.js", pragma, "import React from 'react';", 1},
		{"Taro 3", "/r/package.json", `{"dependencies":{"@tarojs/taro":"^3.6.0","react":"18"}}`, "import Taro from '@tarojs/taro';", 1},
	} {
		text := testCase.imported + "\nexport const View = () => <div />;\n"
		files := vfstest.FromMap(map[string]string{testCase.config: testCase.content, "/r/view.jsx": text}, true)
		_, analyzed := AnalyzeSource(files, SourceInput{Root: "/r", File: "view.jsx", Text: &text}, resolve, model.AnalysisOptions{
			ConfiguredJsxFactory: (&maintanalysis.BabelJsx{}).ConfiguredFactory,
		})
		got := 0
		for _, finding := range analyzed.Findings {
			if finding.RuleID() == "unused-import" {
				got++
			}
		}
		if got != testCase.want {
			t.Errorf("%s: %d unused imports, want %d", testCase.label, got, testCase.want)
		}
	}
}
