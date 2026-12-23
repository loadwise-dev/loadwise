package analysis

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// reasonFor classifies one file of a small project. The project's own sources
// carry the notice in houseNotice.
func reasonFor(t *testing.T, project map[string]string, file string) string {
	t.Helper()
	disk := make(map[string]string)
	inventory := []string{}
	for name, text := range project {
		disk["/shop/"+name] = text
		inventory = append(inventory, name)
	}
	return newCopiedFiles(vfstest.FromMap(disk, true), "/shop", inventory).reason(file)
}

const houseNotice = "/*\n * Copyright (c) 2021 Harbor Trading Ltd.\n * Licensed under the MIT licence.\n */\n"

func houseProject(file, text string) map[string]string {
	return map[string]string{
		"package.json":      `{"name":"harbor-shop","repository":"github:harbor-trading/shop"}`,
		"src/cart.ts":       houseNotice + "export const cart = [];",
		"src/order.ts":      houseNotice + "export const order = 1;",
		"src/invoice.ts":    houseNotice + "export const invoice = 1;",
		"scripts/deploy.js": "run();",
		file:                text,
	}
}

func TestUpstreamCopies(t *testing.T) {
	const body = "\nvar state = 1;\n"
	for _, test := range []struct{ name, file, text string }{
		{"title and file agree", "web/js/slidewidget.js", "// SlideWidget, copyright (c) by Ada Moss and others\n// Distributed under an MIT license: https://slidewidget.example/LICENSE" + body},
		{"plugin in the library's folder", "web/js/slidewidget/arrows.js", "// SlideWidget, copyright (c) by Ada Moss and others\n// Distributed under an MIT license: https://slidewidget.example/LICENSE" + body},
		{"titled as a plugin", "web/js/gridly/gridly.legend.js", "/* Gridly plugin for drawing legends.\n\nCopyright (c) 2012 Ada Moss.\nLicensed under the MIT license.\n*/" + body},
		{"release banner", "web/js/shared.js", "/*!\n * Gridly Core 3.4.1\n * https://gridly.example/\n * Copyright 2019 Ada Moss\n */" + body},
		{"release in the file name", "src/crypto/tinyhash-1.8.0.js", "import { seed } from './seed'\n\n// Copyright (c) 2005  Ada Moss\n// All Rights Reserved." + body},
		{"build recipe above a pinned copy", "src/crypto/tinyhash-1.8.0.js", "// 1. Clone https://github.com/adamoss/tinyhash and run npm run build\n// 2. Copy the output below" + body},
		{"dated release", "src/crypto/tinyhash-2014-03-01.js", "// Copyright (c) 2005  Ada Moss" + body},
		{"vendor folder", "src/vendor/helpers.ts", "/* Copyright (c) 2015 Ada Moss */" + body},
		{"repository and licence", "src/upload/chunker.js", "const window = {};\n\n/*\n * MIT Licensed\n * https://github.com/adamoss/chunker.js\n */\n(function () {})();"},
		{"TypeScript copy of a script", "src/search/fold-text.ts", "/**\n * fold-text.js\n * https://github.com/adamoss/text-tools\n *\n * Licensed under the Apache License, Version 2.0\n */" + body},
		{"BSD clauses", "web/js/slidewidget.js", "/*\n * SlideWidget\n * Copyright (c) 2010, Ada Moss\n * The name may not endorse products derived from\n * this software.\n */" + body},
	} {
		if reason := reasonFor(t, houseProject(test.file, test.text), test.file); reason != upstreamReason {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestOwnFilesWithNotices(t *testing.T) {
	const body = "\nvar state = 1;\n"
	for _, test := range []struct{ name, file, text string }{
		{"project notice", "src/refund.js", houseNotice + body},
		{"project notice in a versioned file", "src/api-v2.1.js", houseNotice + body},
		{"project notice in a vendor folder", "src/vendor/bridge.js", houseNotice + body},
		{"project release banner", "src/refund.js", "/*! Refund 2.1.0 | (c) Harbor Trading | MIT */" + body},
		{"banner titled after the project", "src/refund.js", "/*!\n * Harbor Shop Refunds 2.1.0\n * Copyright 2025 Quayside Labs Ltd.\n */" + body},
		{"shorter company name", "src/vendor/refund.js", "/* Copyright 2024 Harbor */" + body},
		{"one contributor's notice", "src/refund.js", "/*\n * Copyright (C) 2020 Ada Moss\n * This program is free software.\n */" + body},
		{"contributor names the file", "src/refund.ts", "/*\n * refund.ts\n * Copyright (C) 2020 Ada Moss\n */" + body},
		{"licence without a holder", "src/refund.js", "// Licensed under the Apache License, Version 2.0 (the \"License\")\n// See the NOTICE file for copyright ownership." + body},
		{"port", "src/chunker.js", "// Based on https://github.com/adamoss/chunker (MIT)\n// Rewritten without callbacks" + body},
		{"adapted copy", "src/vendor/chunker.js", "/* Copyright 2022 Ada Moss\n * Adapted from https://github.com/adamoss/chunker */" + body},
		{"bare link", "src/chunker.js", "// https://github.com/adamoss/chunker" + body},
		{"link to another file", "src/refund.js", "// https://github.com/adamoss/chunker, MIT license, explains the limit" + body},
		{"own repository", "src/shop.js", "// https://github.com/harbor-trading/shop, MIT license" + body},
		{"no header", "src/vendor/refund.js", body},
		{"notice below the top", "src/chunker.js", strings.Repeat("work();\n", 800) + "/*! Chunker 1.2.3 (c) 2019 Ada Moss */" + body},
		{"empty", "src/vendor/refund.js", ""},
		{"unfinished comment", "src/refund.js", "/* Copyright"},
	} {
		if reason := reasonFor(t, houseProject(test.file, test.text), test.file); reason != "" {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

// A company header on most files marks them as authored here, even when no
// manifest or licence names the company.
func TestHouseNoticeWithoutManifest(t *testing.T) {
	notice := "/*!\n * Ledger 4.2.0\n * Copyright 2020 Northwind Mills\n */\n"
	project := map[string]string{"src/ledger/a.js": notice, "src/ledger/b.js": notice, "src/ledger/c.js": notice}
	if reason := reasonFor(t, project, "src/ledger/a.js"); reason != "" {
		t.Errorf("house notice: got %q", reason)
	}
	delete(project, "src/ledger/b.js")
	delete(project, "src/ledger/c.js")
	project["src/app.js"] = "start();"
	if reason := reasonFor(t, project, "src/ledger/a.js"); reason != upstreamReason {
		t.Errorf("single library: got %q", reason)
	}
}

func TestLicensedLibraryFolder(t *testing.T) {
	const license = "The MIT License\n\nCopyright (c) 2013 Ada Moss\n\nThe above copyright notice shall be included"
	for _, test := range []struct {
		file, license, text string
		want                bool
	}{
		{"server/libs/ziptool/lib/entry.js", "server/libs/ziptool/LICENSE", license, true},
		{"public/scripts/ziptool/entry.js", "public/scripts/ziptool/LICENSE.md", license, true},
		{"packages/ziptool/entry.js", "packages/ziptool/LICENSE", license, false},
		{"server/libs/ziptool/entry.ts", "server/libs/ziptool/LICENSE", license, false},
		{"server/libs/ziptool/entry.js", "server/libs/LICENSE", license, false},
		{"server/libs/ziptool/entry.js", "server/libs/ziptool/LICENSE", "Copyright (c) 2021 Harbor Trading Ltd.", false},
		{"server/libs/ziptool/entry.js", "server/libs/ziptool/LICENSE", "Apache License", false},
	} {
		project := houseProject(test.file, "var state = 1;")
		project[test.license] = test.text
		if got := reasonFor(t, project, test.file) == upstreamReason; got != test.want {
			t.Errorf("%s with %s: got %v", test.file, test.license, got)
		}
	}
}

func TestOwnSourceMap(t *testing.T) {
	for text, want := range map[string]bool{
		"var a = 1;\n//# sourceMappingURL=view.js.map":                     true,
		"var a = 1;\r\n//# sourceMappingURL=view.js.map\r\n":               true,
		"var a = 1;\n//# sourceMappingURL=view.js.map\nvar b = 1;":         false,
		"var trailer = '//# sourceMappingURL=view.js.map';":                false,
		"var trailer = `\n//# sourceMappingURL=${name}.map`":               false,
		"//# sourceMappingURL=view.js.map\nvar a = 1;\n// see view.js.map": false,
	} {
		if got := reasonFor(t, houseProject("lib/view.js", text), "lib/view.js") == emittedReason; got != want {
			t.Errorf("%q: got %v", text, got)
		}
	}
	const mapped = "let a = 1;\n//# sourceMappingURL=view.js.map"
	if reason := reasonFor(t, houseProject("lib/view.ts", mapped), "lib/view.ts"); reason != "" {
		t.Errorf("TypeScript source: got %q", reason)
	}
}

func TestDuplicateCopies(t *testing.T) {
	const library = "/* Copyright (c) 2015 Ada Moss */"
	files := vfstest.FromMap(map[string]string{
		"/shop/vendor/one.js": library, "/shop/vendor/two.js": library, "/shop/src/own.js": "own();",
	}, true)
	for _, test := range []struct {
		sites []string
		want  bool
	}{
		{[]string{"vendor/one.js", "vendor/two.js"}, true},
		{[]string{"vendor/one.js", "src/own.js"}, false},
		{[]string{"src/own.js", "vendor/one.js", "vendor/two.js"}, false},
	} {
		index := CreateDuplicateIndexOn(files)
		for _, site := range test.sites {
			index.AddExtracted(site, sharedImplementation())
		}
		findings := index.Findings()
		ContextualizeCopies(files, "/shop", test.sites, findings)
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != test.want {
			t.Errorf("%v: want contextual %v", test.sites, test.want)
		}
	}
}

func TestContextualizeCopiesScope(t *testing.T) {
	project := map[string]string{"/shop/vendor/one.js": "/* Copyright (c) 2015 Ada Moss */", "/shop/src/own.js": "own();"}
	files := vfstest.FromMap(project, true)
	inventory := []string{"vendor/one.js", "src/own.js", "missing.js"}
	findings := findingsAt("var-declaration", "vendor/one.js", "src/own.js", "missing.js")
	findings = append(findings, findingsAt("circular-dependency", "vendor/one.js")...)
	findings = append(findings, findingsAt("var-declaration", "vendor/one.js")...)
	findings[4].Set("contextualReason", "Earlier evidence.")
	ContextualizeCopies(files, `\shop\`, inventory, findings)
	want := []string{upstreamReason, "", "", "", "Earlier evidence."}
	for index, finding := range findings {
		if got := finding.String("contextualReason"); got != want[index] {
			t.Errorf("%s in %s: got %q", finding.RuleID(), finding.File(), got)
		}
	}
	ContextualizeCopies(nil, "/shop", inventory, findings)
	ContextualizeCopies(files, "", inventory, findings)
}

func findingsAt(id string, files ...string) []*rule.Finding {
	findings := []*rule.Finding{}
	for _, file := range files {
		findings = append(findings, rule.NewFinding(file, 1, 1, id, ""))
	}
	return findings
}

func sharedImplementation() *model.ExtractedImplementations {
	return &model.ExtractedImplementations{Implementations: []model.Implementation{{Key: "shared", Line: 1, Column: 1}}}
}

func TestLineStartComments(t *testing.T) {
	for header, want := range map[string][]string{
		"// one\n// two\ncode() // three\n/* four\n */ more()\n// five": {"// one\n// two\n", "/* four\n */", "// five"},
		"code()\n /* indented */\n/* cut off":                           {"/* cut off"},
		"/*/ still open */\n\n// next\n\n// last\n":                     {"/*/ still open */", "// next\n", "// last\n"},
		"const text = '/* no */'":                                       {},
	} {
		if got := lineStartComments(header); !slices.Equal(got, want) {
			t.Errorf("%q: got %q", header, got)
		}
	}
}
