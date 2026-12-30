package frontendfrontend

import (
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func TestClientModuleNeedsRuntimeEvidence(t *testing.T) {
	for _, sample := range []struct {
		statement string
		client    bool
	}{
		{"import type { ReactNode } from 'react'", false},
		{"import { type Ref, type Component } from 'vue'", false},
		{"import type * as React from 'react'", false},
		{"import { type Ref, ref } from 'vue'", true},
		{"import React, { type ReactNode } from 'react'", true},
		{"import 'react'", true},
		{"import {} from 'react'", true},
	} {
		const name = "service.ts"
		project := testprogram.New(t, map[string]string{name: sample.statement + "; import lodash from 'lodash';"})
		source := project.File(t, name)
		context := rule.NewContext(project.Engine.Scan, project.Engine, source, "perf")
		if got := isClientModule(context, source); got != sample.client {
			t.Errorf("%s: got client=%t, want %t", sample.statement, got, sample.client)
		}
	}
}

// The cases of the proveBarrelSubpaths tests of test/performance/frontend/review-previews.test.ts.

type probedFiles struct {
	vfs.FS
	probed *[]string
}

func (files probedFiles) FileExists(filename string) bool {
	*files.probed = append(*files.probed, filename)
	return files.FS.FileExists(filename)
}

// subpathsOf proves the subpaths of widget.tsx's first import, and returns the files the proof asked about.
func subpathsOf(t *testing.T, files map[string]string, adjust ...func(*core.CompilerOptions)) (map[string]string, []string) {
	t.Helper()
	project := testprogram.New(t, files, adjust...)
	declaration := testprogram.Find(project.File(t, "widget.tsx"), ast.IsImportDeclaration)
	probed := []string{}
	project.Engine.FS = probedFiles{FS: project.Engine.FS, probed: &probed}
	destinations := proveBarrelSubpaths(&rule.Context{Scan: project.Engine.Scan, Program: project.Engine}, declaration, project.Engine.Options)
	if destinations == nil {
		return nil, probed
	}
	proven := map[string]string{}
	for _, name := range destinations.Keys() {
		subpath, _ := destinations.Get(name)
		proven[name], _ = subpath.(string)
	}
	return proven, probed
}

var dateFnsFiles = map[string]string{
	"package.json": `{"type":"module"}`,
	"widget.tsx":   `import { format as formatDate, parse as parseDate } from "date-fns";`,
	"node_modules/date-fns/package.json": `{"name":"date-fns","version":"1.0.0","type":"module","sideEffects":false,` +
		`"exports":{".":"./index.js","./format":"./format.js","./parse":"./parse.js"}}`,
	"node_modules/date-fns/index.d.ts":   "export { format } from \"./format.js\";\nexport { parse } from \"./parse.js\";\n",
	"node_modules/date-fns/format.d.ts":  "export declare function format(): number;\n",
	"node_modules/date-fns/format.js":    "export function format() { return 1; }\n",
	"node_modules/date-fns/alternate.js": "export function format() { return 2; }\n",
	"node_modules/date-fns/parse.d.ts":   "export declare function parse(): number;\n",
	"node_modules/date-fns/parse.js":     "export function parse() { return 3; }\n",
}

func TestBarrelProofSkipsRuntimeReExportsOfUnrelatedNames(t *testing.T) {
	files := maps.Clone(dateFnsFiles)
	files["node_modules/date-fns/index.js"] = "export { default as otherName } from \"./unrelated-runtime.js\";\n" +
		"export { format } from \"./format.js\";\nexport { parse } from \"./parse.js\";\n"

	proven, probed := subpathsOf(t, files)

	if !maps.Equal(proven, map[string]string{"format": "date-fns/format", "parse": "date-fns/parse"}) {
		t.Errorf("proven %v", proven)
	}
	if !slices.ContainsFunc(probed, func(filename string) bool { return path.Base(filename) == "format.js" }) {
		t.Fatal("the probe record saw no resolution")
	}
	for _, filename := range probed {
		if strings.HasPrefix(path.Base(filename), "unrelated-runtime.") {
			t.Errorf("resolved an unrelated re-export: %s", filename)
		}
	}
}

func TestBarrelProofRespectsExplicitExportsAndDefersAmbiguousStars(t *testing.T) {
	proven := map[string]string{"format": "date-fns/format", "parse": "date-fns/parse"}
	cases := map[string]map[string]string{
		`export * from "./format.js";`:                                          proven,
		`export * from "./alternate.js"; export { format } from "./format.js";`: proven,
		`export * from "./format.js"; export { format } from "./alternate.js";`: nil,
		`export * from "./format.js"; export * from "./alternate.js";`:          nil,
	}
	for exports, want := range cases {
		files := maps.Clone(dateFnsFiles)
		files["node_modules/date-fns/index.js"] = exports + "\nexport { parse } from \"./parse.js\";\n"

		if got, _ := subpathsOf(t, files); !maps.Equal(got, want) {
			t.Errorf("%s: proven %v, want %v", exports, got, want)
		}
	}
}

func TestBarrelProofFollowsTheImportConditionUnderPreserveAndBundler(t *testing.T) {
	preserve := func(options *core.CompilerOptions) {
		options.Module, options.ModuleResolution = core.ModuleKindPreserve, core.ModuleResolutionKindBundler
	}
	cases := map[string]map[string]string{
		"./alternate.js": nil,
		"./format.js":    {"format": "date-fns/format"},
	}
	for target, want := range cases {
		files := maps.Clone(dateFnsFiles)
		files["widget.tsx"] = `import { format as formatDate } from "date-fns";`
		files["node_modules/date-fns/package.json"] = `{"name":"date-fns","sideEffects":false,"exports":{".":"./index.js",` +
			`"./format":"./format.js","./internal-format":{"import":"` + target + `","require":"./format.js"}}}`
		files["node_modules/date-fns/index.js"] = "export { format } from \"date-fns/internal-format\";\n"
		files["node_modules/date-fns/index.d.ts"] = "export { format } from \"./format.js\";\n"

		if got, _ := subpathsOf(t, files, preserve); !maps.Equal(got, want) {
			t.Errorf("import condition %s: proven %v, want %v", target, got, want)
		}
	}
}
