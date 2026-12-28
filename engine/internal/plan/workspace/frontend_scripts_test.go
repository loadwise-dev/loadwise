package workspace

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestScriptsWithComponentCodeAreFrontendSources(t *testing.T) {
	for name, sample := range map[string]struct {
		file, text string
		frontend   bool
	}{
		"JSX in .js":                   {"src/view.js", "export const View = () => <div />;\n", true},
		"fragment in .mjs":             {"view.mjs", "export const view = <>text</>;\n", true},
		"React import":                 {"lib/hooks.js", "import {useState} from 'react';\n", true},
		"React Native require":         {"index.js", "const {AppRegistry} = require('react-native');\n", true},
		"markup in a string":           {"server.js", "exports.page = '<div></div>';\n", false},
		"markup in a comment":          {"server.js", "// import React from 'react'; <App />\nexports.ready = true;\n", false},
		"another package":              {"server.js", "const reactive = require('reactivex');\n", false},
		"vendored bundle":              {"vendor/library.js", "const react = require('react');\n", false},
		"default export of an element": {"root.js", "export default <App />;\n", true},
		"Windows line endings":         {"view.js", "export function View() {\r\n  return (\r\n    <Text>\r\n    </Text>\r\n  );\r\n}\r\n", true},
		"Flow type parameter":          {"list.js", "// @flow\nexport const first = <T>(items: Array<T>): T => items[0];\n", false},
		"Flow beside JSX":              {"list.js", "const first = <T>(items: Array<T>): T => items[0];\nexport const View = () => <p>text</p>;\n", true},
		"operators of a grammar":       {"mode.js", "exports.operator = /=|<>|<=/;\n", false},
		"empty file":                   {"empty.js", "", false},
		"comparison in a plain file":   {"math.js", "exports.below = (left, right) => left < right && right > 1;\n", false},
	} {
		_, probe := probeProject(t, map[string]string{sample.file: sample.text})
		if probe() != sample.frontend {
			t.Errorf("%s: frontend = %v, want %v", name, !sample.frontend, sample.frontend)
		}
	}
}

func TestReactNativeDependencyIsFrontend(t *testing.T) {
	_, probe := probeProject(t, map[string]string{"package.json": `{"dependencies":{"react-native":"*"}}`})
	if !probe() {
		t.Error("a React Native project has no frontend")
	}
}

func TestScriptsAreReadComponentFoldersFirstAndBounded(t *testing.T) {
	files := []string{"a.js", "b.ts", "lib/c.js", "src/d.js"}
	if ordered := probableComponents(files); !slices.Equal(ordered, []string{"src/d.js", "a.js", "lib/c.js"}) {
		t.Errorf("order %v", ordered)
	}
}

func TestScriptsAreReadOnceAndNoMoreThanTheLimitInOnePlan(t *testing.T) {
	root := monorepo(t, map[string]string{"first/view.js": "export const View = () => <div />;\n", "second/main.js": "exports.ready = true;\n"})
	planner := newPlanner(root, Options{Lister: newSystemLister(root)})
	if planner.hasFrontendSources("second") || !planner.hasFrontendSources("first") {
		t.Fatal("wrong folder has the component")
	}
	writeFixture(t, root, map[string]string{"second/main.js": "export const View = () => <div />;\n"})
	if planner.hasFrontendSources("second") {
		t.Error("a script was read twice")
	}
	planner = newPlanner(root, Options{Lister: newSystemLister(root)})
	for index := range maximumProbedScripts {
		planner.probedScripts[strconv.Itoa(index)] = false
	}
	if planner.hasFrontendSources("first") {
		t.Error("a script was read beyond the limit")
	}
}

func TestAccessibilityNamesComponentScriptsItCannotRead(t *testing.T) {
	for name, sample := range map[string]struct {
		files   map[string]string
		leftOut bool
	}{
		"JSX in .js":    {map[string]string{"src/App.js": "export default () => <img />;\n"}, true},
		"plain scripts": {map[string]string{"main.js": "exports.ready = true;\n", "index.html": "<html></html>"}, false},
		"with manifest": {map[string]string{"package.json": `{}`, "App.js": "export default () => <img />;\n"}, false},
	} {
		root := monorepo(t, sample.files)
		source, err := DiscoverSource(root, Options{Project: ".", Lister: newSystemLister(root)}, []string{"a11y"})
		if err != nil {
			t.Fatal(err)
		}
		noted := slices.ContainsFunc(source.Notes, func(note string) bool { return strings.Contains(note, "left out 1 ") })
		if source.ComponentsLeftOut != sample.leftOut || noted != sample.leftOut {
			t.Errorf("%s: left out %v, notes %v", name, source.ComponentsLeftOut, source.Notes)
		}
	}
}

func TestLooseComponentsStayNamedWhenTheScanSkipsTheProgram(t *testing.T) {
	root := monorepo(t, map[string]string{
		"client/tsconfig.json": strictTsconfig,
		"client/index.ts":      quietSource,
		"loose/view.jsx":       "export const View = () => <img />;\n",
	})
	source, err := DiscoverSource(root, Options{Project: ".", Lister: newSystemLister(root)}, []string{"a11y"})
	if err != nil {
		t.Fatal(err)
	}
	if !source.ComponentsLeftOut {
		t.Errorf("not left out: %+v %v", source, source.Notes)
	}
}
