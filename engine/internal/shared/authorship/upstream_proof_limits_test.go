package authorship

import (
	"strings"
	"testing"
)

const companyHeader = "/*\n * Copyright (c) Contoso Corporation. All rights reserved.\n * See License.txt in the project root for license information.\n */\n"

func TestCompanyHeaderInItsOwnRepository(t *testing.T) {
	signedModule := func(license, header string) map[string]string {
		return map[string]string{"LICENSE": license, "src/cloud/a.ts": header, "src/cloud/b.ts": header, "src/cloud/c.ts": header,
			"src/d.ts": "export const d = 1\n", "src/e.ts": "export const e = 1\n", "src/f.ts": "export const f = 1\n", "src/g.ts": "export const g = 1\n"}
	}
	expectHidden(t, signedModule(rootMIT, companyHeader), "src/cloud/a.ts", true)
	// The text of the Apache licence names nobody, so it does not belong to somebody else.
	expectHidden(t, signedModule("Apache License\nVersion 2.0, January 2004\n", companyHeader), "src/cloud/a.ts", false)
	// The header names the file that is there: the company joined a project that somebody else started.
	present := "/*\n * Copyright (c) Contoso Corporation.\n * See LICENSE in the project root.\n */\n"
	expectHidden(t, signedModule(rootMIT, present), "src/cloud/a.ts", false)
	listed := signedModule(rootMIT, companyHeader)
	listed["License.txt"] = "Contoso terms\n"
	expectHidden(t, listed, "src/cloud/a.ts", false)
}

func TestSignedFolderThatUsesTheProject(t *testing.T) {
	project := map[string]string{"LICENSE": rootMIT, "src/a.ts": companyHeader + "import { feature } from './features/feature'\n", "src/b.ts": companyHeader, "src/c.ts": companyHeader,
		"src/features/feature.ts": "export const feature = 1\n", "src/features/e.ts": "export const e = 1\n", "src/features/f.ts": "export const f = 1\n", "src/features/g.ts": "export const g = 1\n"}
	expectHidden(t, project, "src/b.ts", false)
	project["src/a.ts"] = companyHeader + "import { shared } from './shared/base'\n"
	project["src/shared/base.ts"] = companyHeader
	expectHidden(t, project, "src/b.ts", true)
}

func TestEnterpriseFolderUnderAnotherLicence(t *testing.T) {
	header := "/*\n * Copyright (c) 2024 Contoso Inc.\n * Governed by the Business Source License included in the LICENSE.txt file in the project's root directory.\n */\nexport const plan = 1\n"
	expectHidden(t, map[string]string{"LICENSE": "GNU GENERAL PUBLIC LICENSE\n", "LICENSE.txt": "Dual licensed\n", "src/enterprise/plan.js": header}, "src/enterprise/plan.js", false)
}

func TestH5PLibraryOfTheProjectItself(t *testing.T) {
	library := func(manifest string) map[string]string {
		return map[string]string{"package.json": `{"name":"h5p-word-quiz","author":"Ada Moss"}`, "H5P.WordQuiz-1.0/library.json": manifest, "H5P.WordQuiz-1.0/quiz.js": "export default 1\n"}
	}
	expectHidden(t, library(`{"machineName":"H5P.WordQuiz","author":"Somebody"}`), "H5P.WordQuiz-1.0/quiz.js", false)
	project := library(`{"machineName":"H5P.WordQuiz","author":"Ada Moss"}`)
	project["package.json"] = `{"name":"course-tools","author":"Ada Moss"}`
	expectHidden(t, project, "H5P.WordQuiz-1.0/quiz.js", false)
	project["H5P.WordQuiz-1.0/library.json"] = `{"machineName":"H5P.WordQuiz"}`
	expectHidden(t, project, "H5P.WordQuiz-1.0/quiz.js", false)
	project["H5P.WordQuiz-1.0/library.json"] = `{"machineName":"H5P.WordQuiz","author":"Joubel"}`
	expectHidden(t, project, "H5P.WordQuiz-1.0/quiz.js", true)
}

func TestNumberedFolderThatIsNoRelease(t *testing.T) {
	for _, name := range []string{"192.168.1.10", "2024.01.15.2"} {
		file := "public/devices/" + name + "/panel.js"
		expectHidden(t, map[string]string{file: "var panel = 1\n"}, file, false)
	}
}

func TestPurifierAmongTheLibrariesOfAnApplication(t *testing.T) {
	purifier := "<?php\n/*! @mainpage\n *\n * HTML Purifier is an HTML filter that will take an arbitrary snippet\n */\nclass HTMLPurifier {}\n"
	project := map[string]string{"app/library/HTMLPurifier.php": purifier, "app/library/HTMLPurifier/Lexer.php": "<?php\nclass HTMLPurifier_Lexer {}\n",
		"app/library/Orders.php": "<?php\nclass Orders {}\n", "app/docs/help.html": "<html></html>\n", "app/a.php": "<?php\n", "web/b.php": "<?php\n", "web/c.php": "<?php\n"}
	expectHidden(t, project, "app/library/HTMLPurifier/Lexer.php", true)
	expectHidden(t, project, "app/library/Orders.php", false)
	expectHidden(t, project, "app/docs/help.html", false)
	release := map[string]string{"libraries/purifier/library/HTMLPurifier.php": purifier, "libraries/purifier/library/HTMLPurifier.auto.php": "<?php\n",
		"libraries/purifier/maintenance/generate-includes.php": "<?php\n", "libraries/purifier/docs/index.html": "<html></html>\n", "a.php": "<?php\n", "b.php": "<?php\n", "c.php": "<?php\n"}
	expectHidden(t, release, "libraries/purifier/docs/index.html", true)
}

func TestOwnModuleOfQt(t *testing.T) {
	banner := "/*\n** This file is part of the QtWebEngine module of the Qt Toolkit.\n*/\nvar page = 1\n"
	expectHidden(t, map[string]string{"src/page.js": banner, "a.js": "", "b.js": "", "c.js": ""}, "src/page.js", true)
	expectHidden(t, map[string]string{"package.json": `{"name":"qtwebengine"}`, "src/page.js": banner, "a.js": "", "b.js": "", "c.js": ""}, "src/page.js", false)
}

func TestHelperForALibraryIsNotTheLibrary(t *testing.T) {
	helper := "/**\n * Copyright 2013 Grace Hopper\n * Licensed under the MIT license\n *\n * Dropdown is a small helper around the jQuery library\n */\nfunction open() {}\n"
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "js/dropdown.js": helper}, "js/dropdown.js", false)
}

func TestReferenceToAnArticle(t *testing.T) {
	header := "/*\n * Copyright (c) 2014 Grace Hopper\n * Licensed under the MIT license.\n * Orders the rows without a full sort.\n * See https://encyclopedia.example/wiki/Quickselect for more details.\n */\nfunction select() {}\n"
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "src/quickselect.js": header}, "src/quickselect.js", false)
	apart := strings.Replace(header, " * Orders the rows without a full sort.\n", " *\n", 1)
	expectHidden(t, map[string]string{"LICENSE": rootMIT, "src/quickselect.js": apart}, "src/quickselect.js", false)
}

func TestPageOfTheProjectBesideALibrary(t *testing.T) {
	library := "// MIT License:\n// Copyright (c) 2010, Joe Walnes\nfunction Chart() {}\n"
	files := map[string]string{"LICENSE": rootMIT, "src/lib/chart.js": library, "src/lib/chart-viewer.html": `<html><script src="chart.js"></script></html>`}
	expectHidden(t, files, "src/lib/chart-viewer.html", false)
}
