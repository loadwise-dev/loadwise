package authorship

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

const plainCode = "var state = 1;\n"

func withFiles(project map[string]string, files map[string]string) map[string]string {
	for file, text := range files {
		project[file] = text
	}
	return project
}

func TestLibraryFolders(t *testing.T) {
	manifest := func(name, repository string) string {
		return fmt.Sprintf(`{"name":%q,"repository":{"url":"git+https://github.com/%s.git"}}`, name, repository)
	}
	for _, test := range []struct {
		name, file, text string
		others           map[string]string
		want             string
	}{
		{"installed by a package manager", "web/bower_components/gridly/demo.html", "<p>x</p>", nil, installedReason},
		{"release in the folder", "web/lib/Gridly-1.9.4/demo/index.html", "<p>x</p>", nil, releaseReason},
		{"release folder below the library's name", "web/public/gridly/1.15.1/standalone.js", plainCode, nil, releaseReason},
		{"revision of an own page", "web/static/checkout-v2.1/checkout.js", plainCode, nil, ""},
		{"folder named after a day", "web/exports/statement-2024.01.15/view.js", plainCode, nil, ""},
		{"file named after a day", "web/exports/statement-2024.01.15.js", plainCode, nil, ""},
		{"release in the file name", "client/kits/gridly@4.3.6.js", plainCode, nil, releaseReason},
		{"own notice below a release name", "client/kits/gridly@4.3.6.js", houseNotice + plainCode, nil, ""},
		{"own release folder", "web/lib/harbor-shop-1.9.4/index.html", "<p>x</p>", nil, ""},
		{"model name", "examples/gemini-2.5-crawler/run.py", "run()", nil, ""},
		{"language version", "web/public/python-3.11.2/run.js", plainCode, nil, ""},
		{"numbered upgrade", "src/upgrades/upgrade-1.2.3.js", plainCode, nil, ""},
		{"fixture of a release", "tests/gridly-1.9.4/index.js", plainCode, nil, ""},
		{"frozen documentation", "site/versioned_docs/version-2.1.0/_components/Note.jsx", "export const a = 1;", nil, snapshotReason},
		{"foreign package", "forks/gridly/tsconfig.json", "{}", map[string]string{"forks/gridly/package.json": manifest("gridly", "adamoss/gridly"), "forks/gridly/LICENSE": "MIT"}, manifestReason},
		{"foreign package without a licence", "forks/gridly/tsconfig.json", "{}", map[string]string{"forks/gridly/package.json": manifest("gridly", "adamoss/gridly")}, ""},
		{"renamed fork", "forks/gridly/tsconfig.json", "{}", map[string]string{"forks/gridly/package.json": manifest("quay-grid", "adamoss/gridly"), "forks/gridly/LICENSE": "MIT"}, ""},
		{"fork among the project's packages", "forks/gridly/tsconfig.json", "{}", map[string]string{"pnpm-workspace.yaml": "packages:\n  - 'forks/*'\n", "forks/gridly/package.json": manifest("gridly", "adamoss/gridly"), "forks/gridly/LICENSE": "MIT"}, ""},
		{"fork published under another scope", "forks/gridly/tsconfig.json", "{}", map[string]string{"forks/gridly/package.json": manifest("@quay/gridly", "adamoss/gridly"), "forks/gridly/LICENSE": "MIT"}, ""},
		{"own package", "packages/rates/tsconfig.json", "{}", map[string]string{"packages/rates/package.json": manifest("rates", "harbor-trading/rates"), "packages/rates/LICENSE": "MIT"}, ""},
		{"own notice in a release folder", "web/lib/Gridly-1.9.4/bridge.js", houseNotice + plainCode, nil, ""},
	} {
		if reason := reasonFor(t, withFiles(houseProject(test.file, test.text), test.others), test.file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestThirdPartyFolders(t *testing.T) {
	for _, test := range []struct{ name, file, text, want string }{
		{"library with a licence notice", "src/third-party/backoff.js", "/* Released under the MIT licence */\n" + plainCode, thirdPartyReason},
		{"library named as the original", "src/third-party/backoff.js", "// A copy of the backoff package with one repair\n" + plainCode, thirdPartyReason},
		{"library with a module wrapper", "src/third-party/backoff.js", "if (typeof define === 'function') define(make);\n", thirdPartyReason},
		{"own component that uses a framework", "src/third-party/NewsletterForm.tsx", "import { useState } from 'react'\n", ""},
		{"own wrapper without imports", "src/third-party/intercom.js", "window.Intercom('boot');\n", ""},
		{"own wrapper in a folder", "src/third-party/chat/intercom.js", "window.Intercom('boot');\n", ""},
		{"library", "src/_thirdparty/socket/backoff.js", "import { wait } from './wait.js'\n", thirdPartyReason},
		{"Python library", "tools/_vendor/files/pool.py", "from asyncio import wait\n", thirdPartyReason},
		{"relative import of the project", "src/thirdParty/billing/client.ts", "import { cart } from '../../cart'\n", ""},
		{"import by alias", "src/thirdParty/billing/client.ts", "import { cart } from '@/cart'\n", ""},
		{"import from a base folder", "src/thirdParty/billing/client.ts", "import { cart } from 'store/cart'\n", ""},
		{"import of the project's package", "examples/third_party/chart.py", "import harbor\n", ""},
		{"integration with a service", "src/third-party/tidepay/charge.ts", "import Tidepay from 'tidepay'\n", ""},
		{"integration through a scoped package", "src/third-party/tidepay/charge.ts", "import { load } from '@tidepay/client'\n", ""},
		{"own notice", "src/third_party/bridge.ts", houseNotice, ""},
		{"ambiguous folder", "src/external/client.ts", "call();", ""},
	} {
		project := withFiles(houseProject(test.file, test.text), map[string]string{
			"src/store/cart.ts": "export const cart = 1;", "src/_thirdparty/socket/wait.js": plainCode, "tools/_vendor/files/queue.py": "size = 1\n",
		})
		if reason := reasonFor(t, project, test.file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestThirdPartyReleases(t *testing.T) {
	const file = "src/third-party/backoff/index.js"
	for sign, want := range map[string]string{
		"src/third-party/backoff/LICENSE": upstreamReason, "src/third-party/LICENSE": thirdPartyReason, "src/third-party/backoff/package.json": thirdPartyReason,
		"src/third-party/backoff/index.min.js": thirdPartyReason, "src/third-party/backoff-extra/index.js": "",
	} {
		if reason := reasonFor(t, withFiles(houseProject(file, plainCode), map[string]string{sign: "{}"}), file); reason != want {
			t.Errorf("%s: got %q", sign, reason)
		}
	}
}

func TestThirdPartyReadme(t *testing.T) {
	const file = "src/third-party/decode.js"
	for readme, want := range map[string]string{
		"From [Tern](https://github.com/adamoss/tern):\n- decode.js\n": thirdPartyReason,
		"From [Tern](https://github.com/adamoss/tern):\n- draw.js\n":   "",
		"See https://github.com/harbor-trading/shop for decode.js\n":   "",
	} {
		if reason := reasonFor(t, withFiles(houseProject(file, plainCode), map[string]string{"src/third-party/README.md": readme}), file); reason != want {
			t.Errorf("%q: got %q", readme, reason)
		}
	}
}

func TestFilesBelow(t *testing.T) {
	inventory := []string{"lib/a/two.js", "lib/a.js", "lib/a-b/one.js", "lib/a/one.js", "lib/a0/one.js", "lib/a/deep/one.js"}
	judge := NewJudge(vfstest.FromMap(map[string]string{}, true), "/shop", func() []string { return inventory })
	if got := judge.filesBelow("lib/a"); !slices.Equal(got, []string{"lib/a/deep/one.js", "lib/a/one.js", "lib/a/two.js"}) {
		t.Errorf("got %q", got)
	}
	if inventory[0] != "lib/a/two.js" {
		t.Error("the inventory of the caller changed its order")
	}
}

// Nothing at the root of a Phoenix or Rails application names the project; the manifest of its front end does.
func TestFrontEndWithoutRootManifest(t *testing.T) {
	const manifest = `{"name":"storefront","repository":"https://github.com/harbor-trading/storefront"}`
	library := map[string]string{"assets/vendor/gridly/package.json": `{"name":"gridly","repository":"https://github.com/adamoss/gridly"}`, "assets/vendor/gridly/draw.js": plainCode}
	for _, test := range []struct {
		name, file, want string
		files            map[string]string
	}{
		{"assets folder", "assets/js/app.js", "", map[string]string{"assets/package.json": manifest}},
		{"licensed client folder", "client/src/app.js", "", map[string]string{"client/package.json": manifest, "client/LICENSE": "MIT"}},
		{"root manifest without a name", "client/src/app.js", "", map[string]string{"package.json": "{}", "client/package.json": manifest, "client/LICENSE": "MIT"}},
		{"library beside the front end", "assets/vendor/gridly/draw.js", manifestReason, map[string]string{"assets/package.json": manifest}},
		{"library without a front end", "assets/vendor/gridly/draw.js", manifestReason, nil},
		{"assets folder of a named project", "assets/js/app.js", "", map[string]string{"package.json": `{"name":"quay"}`, "assets/package.json": manifest}},
	} {
		project := withFiles(withFiles(map[string]string{"lib/shop.ex": "x", test.file: plainCode}, library), test.files)
		if reason := reasonFor(t, project, test.file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

// The library has more files than the project that copied it.
func TestLibraryOutnumbersProject(t *testing.T) {
	notice := "// Copyright 2010 The Tidepool Library Authors. All Rights Reserved.\n"
	project := map[string]string{"package.json": `{"name":"harbor-shop"}`}
	for index := range 40 {
		project[fmt.Sprintf("tidepool-library/pool/part%d.js", index)] = notice
	}
	for index := range 5 {
		project[fmt.Sprintf("src/page%d.js", index)] = plainCode
	}
	project["tidepool-library/pool/demo.html"] = "<p>x</p>"
	if reason := reasonFor(t, project, "tidepool-library/pool/demo.html"); reason != holderReason {
		t.Errorf("library page: got %q", reason)
	}
	if reason := reasonFor(t, project, "src/page1.js"); reason != "" {
		t.Errorf("project file: got %q", reason)
	}
	own := map[string]string{"package.json": `{"name":"shop"}`}
	for index := range 40 {
		own[fmt.Sprintf("packages/tidepool-library/part%d.js", index)] = notice
	}
	for index := range 5 {
		own[fmt.Sprintf("tools/task%d.js", index)] = plainCode
	}
	if reason := reasonFor(t, own, "packages/tidepool-library/part1.js"); reason != "" {
		t.Errorf("company package: got %q", reason)
	}
}

// The notices in a vendor folder never make their holder the project's own.
func TestVendorNoticesOutnumberProject(t *testing.T) {
	project := map[string]string{"package.json": `{"name":"harbor-shop"}`, "src/a.js": plainCode}
	for index := range 20 {
		project[fmt.Sprintf("web/vendor/tern/part%d.js", index)] = "// Copyright (c) 2012 Ada Moss\n"
	}
	if reason := reasonFor(t, project, "web/vendor/tern/part3.js"); reason != upstreamReason {
		t.Errorf("got %q", reason)
	}
}

func TestLibraryNoticesOutnumberProject(t *testing.T) {
	project := map[string]string{"package.json": `{"name":"harbor-shop"}`, "src/a.js": plainCode, "src/b.js": plainCode, "src/c.js": plainCode}
	for index := range 20 {
		project[fmt.Sprintf("src/lib/tern/culture%d.js", index)] = "/* Copyright (c) 2012 Ada Moss */\n"
	}
	if reason := reasonFor(t, project, "src/lib/tern/culture3.js"); reason != upstreamReason {
		t.Errorf("got %q", reason)
	}
}

func TestLibraryMain(t *testing.T) {
	const notice = "/* Copyright (c) 2010, Ada Moss */\n"
	for main, want := range map[string]string{notice: mainReason, plainCode: "", houseNotice: ""} {
		project := withFiles(houseProject("web/public/tern/mode-ini.js", plainCode), map[string]string{"web/public/tern/tern.js": main})
		if reason := reasonFor(t, project, "web/public/tern/mode-ini.js"); reason != want {
			t.Errorf("main file %q: got %q", main, reason)
		}
	}
}

func TestPackageCopies(t *testing.T) {
	own := strings.Repeat("work();\n", minPackageLines)
	long := "const VERSION = '2.4.1';\n" + own
	for _, test := range []struct{ name, file, text, want string }{
		{"copied package", "libs/gridly.js", long, packageReason},
		{"own script around the package", "public/js/gridly.js", own, ""},
		{"wrapper", "libs/gridly.js", "import grid from 'gridly'\n" + long, ""},
		{"short setup", "libs/gridly.js", plainCode, ""},
		{"uses the project", "libs/gridly.js", "import { cart } from '../src/cart'\n" + long, ""},
		{"not installed", "libs/tern.js", long, ""},
		{"source folder", "src/gridly.js", long, ""},
	} {
		project := houseProject(test.file, test.text)
		project["package.json"] = `{"name":"harbor-shop","dependencies":{"gridly":"^2.0.0"}}`
		if reason := reasonFor(t, project, test.file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestGoImportPath(t *testing.T) {
	const file = "internal/k8s/pathquery/parser.go"
	for declared, want := range map[string]string{
		"example.org/tools/pathquery": importReason, "github.com/harbor-trading/shop/internal/k8s/pathquery": "", "example.org/tools/other": "",
	} {
		project := houseProject(file, "package pathquery\n")
		project["internal/k8s/pathquery/doc.go"] = "// Package pathquery reads paths.\npackage pathquery // import \"" + declared + "\"\n"
		if reason := reasonFor(t, project, file); reason != want {
			t.Errorf("%s: got %q", declared, reason)
		}
	}
}

func TestNoticesByNotation(t *testing.T) {
	const notice = "Copyright (c) 2012 Ada Moss"
	for _, test := range []struct {
		name, file, text string
		want             bool
	}{
		{"page of a library", "web/lib/viewer/index.html", "<!DOCTYPE html>\n<!--\n" + notice + "\n-->\n<p>x</p>", true},
		{"page titled after its folder", "web/public/tilecutter/index.html", "<!DOCTYPE html>\n<!--\nTilecutter - Cuts tiles\n" + notice + "\n-->\n<p>x</p>", true},
		{"served page that started from an example", "web/public/viewer/index.html", "<!DOCTYPE html>\n<!--\n" + notice + "\n-->\n<p>x</p>", false},
		{"own page with a notice in its text", "web/public/viewer/index.html", "<p>" + notice + "</p>", false},
		{"Python copy in a vendor folder", "tools/vendor/seal.py", "#!/usr/bin/env python\n# " + notice + "\nrun()", true},
		{"Python contributor", "tools/seal.py", "# " + notice + "\nrun()", false},
		{"revision keyword", "tools/tiler/tilecut2x.py", "# $Id: tilecut.py 19288 2010-04-02 rouge $\n# " + notice + "\n", true},
		{"name of the linked project", "tools/tilecutter_v2.py", "# " + notice + "\n# http://moss.example/projects/tilecutter/\n", true},
		{"port of a linked source file", "server/tilecutter.go", "// " + notice + "\n// Licensed under the MIT licence.\n// Provenance: https://github.com/adamoss/kit/blob/main/tilecutter.go\n", false},
		{"other linked page", "tools/tilecutter_v2.py", "# " + notice + "\n# http://moss.example/projects/geometry/\n", false},
		{"Java contributor", "server/src/Seal.java", "/*\n * " + notice + "\n */\npackage shop;", false},
		{"declaration comment below the code", "server/vendor/seal.go", "package seal\n\n// " + notice + "\nfunc Seal() {}", false},
		{"licence of the Apache foundation in an external folder", "server/src/external/Seal.java", "/*\n * Licensed to the ASF under one or more agreements.\n * http://www.apache.org/licenses/LICENSE-2.0\n */", false},
	} {
		if got := reasonFor(t, houseProject(test.file, test.text), test.file) == upstreamReason; got != test.want {
			t.Errorf("%s: got %v", test.name, got)
		}
	}
}

func TestBannersWithoutHolder(t *testing.T) {
	for _, test := range []struct {
		name, file, text string
		want             bool
	}{
		{"npm banner", "docs/tide-ui/dist/tide-ui.js", "/**\n * tide-ui - Tide UI draws tables\n * @version v2.1.4\n * @link http://tide.example\n * @license Apache-2.0\n */\n", true},
		{"project page", "web/js/tern.js", "/*\n * tern.js - Drawing for the web\n * MIT Licensed\n * http://code.example/p/tern/\n */\n", true},
		{"repository address of npm", "web/public/cut-view.js", "/**\n * cut-view - 2.0.0\n * Released under the MIT license.\n * git+https://github.com/adamoss/cut-view.git\n */\n", true},
		{"release titled after its home page", "web/kits/tern.js", "/* TernJS 1.29.0\nhttps://ternjs.example/download.html */\n", true},
		{"release with another home page", "web/kits/tern.js", "/* TernJS 1.29.0\nhttps://docs.example/download.html */\n", false},
		{"other name", "web/js/totals.js", "/**\n * tide-ui - Tide UI draws tables\n * @version v2.1.4\n * @license Apache-2.0\n */\n", false},
		{"indented banner without a holder", "web/public/cut.js", " /*! Tern 2.4.1, MIT licence */\n", true},
		{"no release or page", "web/js/tern.js", "/* tern.js - Drawing for the web. MIT Licensed */\n", false},
		{"library in a served folder", "web/public/cut.js", "/* Copyright (c) 2012 Ada Moss */\n", true},
		{"contributor to a served program", "web/public/cut.js", "/* Copyright (c) 2012 Ada Moss\n * This program is free software. */\n", false},
		{"contributor in a Node project", "lib/cut.js", "/* Copyright (c) 2012 Ada Moss */\n", false},
		{"library with an ancestor", "web/kits/tern.compat.js", "/**\n * @license\n * Tern 2.4.1 (Custom Build)\n * Copyright 2012 Ada Moss\n * Based on Gull 1.5.2 <http://gull.example/>\n */\n", true},
		{"local edit of a library", "web/kits/tern.compat.js", "/**\n * @license\n * Tern 2.4.1\n * Copyright 2012 Ada Moss\n * Modified by our team\n */\n", false},
		{"fork that the owner maintains", "web/kits/tern.js", "/**\n * tern - Drawing\n * @version 0.0.9\n * @license MIT, see https://github.com/harbor-trading/tern\n * @copyright 2015 Ada Moss\n */\n", false},
		{"another project of the same owner", "web/kits/loader.js", "/*!\n * Copyright (c) 2021 Harbor Trading Ltd.\n * Version: 0.10.0\n * Released under the MIT license\n * https://github.com/harbor-trading/quaykit/blob/main/LICENSE\n */\n", true},
	} {
		project := houseProject(test.file, test.text)
		project["package.json"] = `{"name":"shop","repository":"github:harbor-trading/shop"}`
		if got := reasonFor(t, project, test.file) == upstreamReason; got != test.want {
			t.Errorf("%s: got %v", test.name, got)
		}
	}
}
