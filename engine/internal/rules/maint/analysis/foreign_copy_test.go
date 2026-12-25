package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestCopiesThatNameAnotherAuthor(t *testing.T) {
	const manifest = `{"name": "@pqr/photo-shop", "author": "Acme Labs <dev@acme.example>", "contributors": [{"name": "Jane Doe"}], "repository": {"url": "git+https://github.com/kubeland/photos.git"}}`
	const licence = "MIT License\n\nCopyright (c) 2020 Acme Labs\n"
	const grant = "// Permission is hereby granted, free of charge, to any person\n// The above copyright notice shall be included\n"
	const code = "\nexport function trace(value) { return value }\n"
	const shim = "// @ts-nocheck\nconst needsShim = typeof window !== 'undefined';\n\n"
	const holder = "// Copyright (c) 2013 The Moss Authors.\n"
	const own = "\nexport class PhotoShop {}\n"
	banner := func(line string) string {
		return "/*!\n * Pixeltrace v1.2.4\n * " + line + "\n * Copyright 2013 Ada Moss\n * Released under the MIT license\n */" + code
	}
	files := vfstest.FromMap(map[string]string{"/repo/package.json": manifest, "/repo/LICENSE": licence}, true)
	bare := vfstest.FromMap(map[string]string{"/repo/package.json": `{"name": "photo-shop"}`}, true)
	for _, sample := range []struct {
		name, file, source, want string
	}{
		{"foreign licence below a shim", "src/dialog.ts", shim + holder + grant + code, uncheckedCopyReason},
		{"foreign licence above a long description", "src/dialog.ts", shim + holder + grant + strings.Repeat("// No warranty.\n", 80) + "\n/** Traces. */" + code, uncheckedCopyReason},
		{"checks stay on", "src/dialog.ts", holder + grant + code, ""},
		{"one rule is off", "src/dialog.ts", "/* eslint-disable no-var */\n" + holder + grant + code, ""},
		{"own licence", "src/dialog.ts", shim + "// Copyright (c) 2013 Acme Labs Authors.\n" + grant + code, ""},
		{"employee or contributor", "src/dialog.ts", shim + "// Copyright (c) 2013 Jane Doe\n" + grant + code, ""},
		{"licence named in one line", "src/dialog.ts", shim + "// Copyright (c) 2013 The Moss Authors. Licensed under the MIT License.\n" + code, ""},
		{"organization that holds the repository", "src/dialog.ts", shim + "// Copyright (c) 2013 The Kubeland Authors\n" + grant + code, ""},
		{"modified by the project", "src/dialog.ts", shim + holder + "// Modifications by Photo Shop\n" + grant + code, ""},
		{"licence without a holder", "src/dialog.ts", shim + grant + code, ""},
		{"licence of a later helper", "src/dialog.ts", shim + code + holder + grant + "function helper() {}", ""},
		{"licence of the first helper", "src/dialog.ts", shim + holder + grant + "function helper() {}\n" + own, ""},
		{"release with its own page", "src/pixeltrace.js", banner("https://moss.example/pixeltrace/"), releasedLibraryReason},
		{"release on a documentation host", "src/moss.pixel.trace.js", "/*! Moss Pixel Trace 1.2\n * http://api.mosspixel.example/trace/\n * Copyright 2013 Moss Foundation\n * MIT license */" + code, releasedLibraryReason},
		{"release without a page", "src/pixeltrace.js", banner("Traces pictures"), ""},
		{"release with the page of its base", "src/pixeltrace.js", banner("https://moss.example/"), ""},
		{"release that mentions a page", "src/pixeltrace.js", banner("Inspired by https://moss.example/pixeltrace"), ""},
		{"release on a page of the project", "src/pixeltrace.js", banner("https://acme.example/pixeltrace"), ""},
		{"release in a source tree", "src/pixeltrace.js", banner("https://github.com/ada/tools/blob/main/pixeltrace.js"), ""},
		{"release of another name", "src/helpers.js", banner("https://moss.example/pixeltrace/"), ""},
		{"release of the project", "src/photo-shop.js", "/*! photo-shop v1.2.0 | MIT License */" + code, ""},
		{"release that the project shares", "src/pixeltrace.js", strings.Replace(banner("https://moss.example/pixeltrace/"), "Released", "Copyright (c) 2021 Acme Labs\n * Released", 1), ""},
		{"release that the package scope shares", "src/pixeltrace.js", strings.Replace(banner("https://moss.example/pixeltrace/"), "Released", "Copyright (c) PQR Ltd\n * Released", 1), ""},
	} {
		finding := rule.NewFinding(sample.file, strings.Count(sample.source, "\n"), 1, "high-branch-complexity", "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(files, parseSource(sample.source), "/repo", sample.file, findings)
		if got := findings[0].String("contextualReason"); got != sample.want {
			t.Errorf("%s: got %q", sample.name, got)
		}
		if finding.String("contextualReason") != "" {
			t.Errorf("%s: the cached finding changed", sample.name)
		}
	}
	source := parseSource(shim + holder + grant + code)
	if got := foreignCopyReason(bare, source, "/repo", "src/dialog.ts"); got != "" {
		t.Errorf("a project that names no owner: got %q", got)
	}
}

func TestCopyWithAnUnreadManifestStaysVisible(t *testing.T) {
	const author = `{"name": "photo-shop", "author": "Acme Labs"`
	source := parseSource("/*!\n * Pixeltrace v1.2.4\n * https://acme.example/pixeltrace\n * Copyright 2013 Ada Moss\n * Released under the MIT license\n */\nexport function trace(value) { return value }\n")
	for name, project := range map[string]map[string]any{
		"over the size limit": {"/repo/package.json": author + `, "contributes": "` + strings.Repeat("x", 64*1024) + `"}`},
		"link":                {"/shared/package.json": author + "}", "/repo/package.json": vfstest.Symlink("/shared/package.json")},
		"unexpected type":     {"/repo/package.json": author + `, "name": 5}`},
	} {
		if got := foreignCopyReason(vfstest.FromMap(project, true), source, "/repo", "src/pixeltrace.js"); got != "" {
			t.Errorf("%s: got %q", name, got)
		}
	}
}
