package authorship

import (
	"strings"
	"testing"
)

const rootMIT = "MIT License\n\nCopyright (c) 2019 Ada Moss\n"

func TestHeaderPointingAtAnotherRepositorysLicence(t *testing.T) {
	header := "/*\n *  Copyright (c) Microsoft Corporation. All rights reserved.\n *  Licensed under the MIT License. See License.txt in the project root for license information.\n */\nexport const event = 1\n"
	contributor := "/*\n * Copyright (c) Grace Hopper\n * See LICENSE in the project root.\n */\nexport const event = 1\n"
	module := map[string]string{"LICENSE": rootMIT, "src/titlebar/event.ts": header, "src/titlebar/dom.ts": header, "src/titlebar/platform.ts": header,
		"src/a.ts": "export const a = 1\n", "src/b.ts": "export const b = 1\n", "src/c.ts": "export const c = 1\n"}
	expectHidden(t, module, "src/titlebar/event.ts", true)
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "src/languages/duckdb.ts": header}, "src/languages/duckdb.ts", false)
	// A few files that keep the header among the project's own scripts are work that it develops further.
	adapted := map[string]string{"LICENSE": rootMIT, "src/client/a.ts": header, "src/client/b.ts": header, "src/client/c.ts": header,
		"src/client/d.ts": "export const d = 1\n", "src/client/e.ts": "export const e = 1\n", "src/client/f.ts": "export const f = 1\n"}
	expectHidden(t, adapted, "src/client/a.ts", false)
	module["LICENSE"] = "Copyright (c) Microsoft Corporation.\n"
	expectHidden(t, module, "src/titlebar/event.ts", false)
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "src/titlebar/event.ts": contributor}, "src/titlebar/event.ts", false)
}

func TestHeaderNamingAnotherLicenceInTheRoot(t *testing.T) {
	header := "/*\n * Copyright (c)2019 ZeroTier, Inc.\n * Use of this software is governed by the Business Source License included\n * in the LICENSE.TXT file in the project's root directory.\n */\nfunction compile() {}\n"
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "src/rules.js": header}, "src/rules.js", true)
	expectHidden(t, map[string]string{"LICENSE": "Business Source License 1.1\n", "src/rules.js": header}, "src/rules.js", false)
}

func TestInstalledH5PLibrary(t *testing.T) {
	files := map[string]string{"assets/H5P.Accordion-1.0/library.json": `{"machineName":"H5P.Accordion","author":"Joubel"}`, "assets/H5P.Accordion-1.0/src/accordion.js": "export default 1\n"}
	expectHidden(t, files, "assets/H5P.Accordion-1.0/src/accordion.js", true)
	files["assets/H5P.Accordion-1.0/library.json"] = `{"machineName":"H5P.Other","author":"Joubel"}`
	expectHidden(t, files, "assets/H5P.Accordion-1.0/src/accordion.js", false)
}

func TestSDKFolderWithALongRelease(t *testing.T) {
	expectHidden(t, map[string]string{"public/camera/11.9.3.508/camera.js": "var camera = 1\n"}, "public/camera/11.9.3.508/camera.js", true)
	expectHidden(t, map[string]string{"public/camera/11.9/camera.js": "var camera = 1\n"}, "public/camera/11.9/camera.js", false)
}

func TestTemplateDocumentationPage(t *testing.T) {
	page := "<html><head><title>Components - Material Dashboard by Creative Tim</title></head></html>"
	expectHidden(t, map[string]string{"documentation/components.html": page}, "documentation/components.html", true)
	expectHidden(t, map[string]string{"src/index.html": page}, "src/index.html", false)
}

func TestLibraryThatDescribesItself(t *testing.T) {
	header := "/**\n * Copyright 2013 Craig Campbell\n * Licensed under the Apache License, Version 2.0\n *\n * Mousetrap is a simple keyboard shortcut library for Javascript\n */\nfunction bind() {}\n"
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "js/mousetrap.js": header}, "js/mousetrap.js", true)
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "js/shortcuts.js": header}, "js/shortcuts.js", false)
}

func TestHomePageBelowALicence(t *testing.T) {
	header := "/*\n * Version 2.1 Copyright (C) Paul Johnston 1999 - 2002.\n * Distributed under the BSD License\n * See http://pajhome.example/crypt/md5 for more info.\n */\nvar hexcase = 0\n"
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "src/md5.js": header}, "src/md5.js", true)
	followed := strings.Replace(header, "for more info", "for the algorithm", 1)
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "src/md5.js": followed}, "src/md5.js", false)
}

func expectHidden(t *testing.T, project map[string]string, file string, hidden bool) {
	t.Helper()
	if reason := reasonFor(t, project, file); (reason != "") != hidden {
		t.Errorf("%s: hidden %v, got %q", file, hidden, reason)
	}
}
