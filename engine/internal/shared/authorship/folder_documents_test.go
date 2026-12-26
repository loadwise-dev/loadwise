package authorship

import (
	"fmt"
	"strings"
	"testing"
)

func TestFolderDocuments(t *testing.T) {
	const (
		moss       = "Copyright (c) 2012 Ada Moss\nAll rights reserved."
		title      = "# Quaygrid for editors\n\nSee https://github.com/adamoss/quaygrid.\n"
		vendored   = "# Vendoring Quaygrid into the shop\n\nSource: https://github.com/adamoss/quaygrid\n"
		ownPackage = `{"name":"grid"}`
	)
	for _, test := range []struct {
		name, want string
		files      map[string]string
	}{
		{"stated in the title", statedFolderReason, map[string]string{"README.md": vendored}},
		{"stated in the title of a package", statedFolderReason, map[string]string{"README.md": vendored, "package.json": ownPackage}},
		{"stated in the first line", statedFolderReason, map[string]string{"README.md": "Vendored from https://github.com/adamoss/quaygrid.git\n\n# Quaygrid\n"}},
		{"stated below the title", statedFolderReason, map[string]string{"README.md": "# Grid\n\nThis folder is an unmodified copy of https://github.com/adamoss/quaygrid.\n"}},
		{"frozen after a migration", statedFolderReason, map[string]string{"README.md": vendored + "## Changes from upstream\nNew namespace. This copy is frozen.\n"}},
		{"separate note", statedFolderReason, map[string]string{"README.md": "# Grid\n", "VENDOR.md": "Copied from https://github.com/adamoss/quaygrid\n"}},
		{"inventory of other folders", "", map[string]string{"VENDOR.md": "Libraries in web/vendor:\n- https://github.com/adamoss/quaygrid\n"}},
		{"titled inventory", "", map[string]string{"VENDORED.md": "# Vendored Libraries\n\n- https://github.com/adamoss/quaygrid\n"}},
		{"guide to vendoring", "", map[string]string{"README.md": "# Vendoring scripts\n\nSee https://github.com/adamoss/quaygrid.\n"}},
		{"title that mentions the library", "", map[string]string{"README.md": "# Order grid (uses the vendored Quaygrid)\n\nhttps://github.com/adamoss/quaygrid\n"}},
		{"adjusted by the team", "", map[string]string{"README.md": "Vendored and adjusted Quaygrid v3.2.1.\n\nhttps://github.com/adamoss/quaygrid\n"}},
		{"changed by the team", "", map[string]string{"README.md": vendored + "Local modifications: we removed the toolbar.\n"}},
		{"maintained fork", "", map[string]string{"README.md": "# grid (vendored fork)\n\nUpstream: https://github.com/adamoss/quaygrid\n"}},
		{"own source", "", map[string]string{"README.md": "Vendored from https://github.com/harbor-trading/grid\n"}},
		{"another folder is the copy", "", map[string]string{"README.md": "# Grid\n\nThe fonts in public/fonts are vendored from https://github.com/adamoss/quayfonts.\n"}},
		{"Chromium record", statedFolderReason, map[string]string{"README.chromium": "Name: quaygrid\nURL: https://quaygrid.example/\nLicense: BSD\n"}},
		{"readme and licence of a library", documentsReason, map[string]string{"README.md": title, "LICENSE": moss}},
		{"readme and changelog of a library", documentsReason, map[string]string{"readme.html": "<h1>Quaygrid for editors</h1> <a href=\"http://www.quaygrid.example\">home</a> <h3>License</h3> LGPL", "changelog.html": "<h3>15 Feb</h3>",
			"scripts/grid.core.js": "/*\n * Author      : Ada Moss\n * License     : LGPL\n * Project     : http://www.quaygrid.example/\n */\n"}},
		{"integration with a service", "", map[string]string{"README.md": "# Quaygrid payments\n\nPays through https://quaygrid.example.\n\n## License\nMIT\n", "CHANGELOG.md": "1.0"}},
		{"integration under a plain licence", "", map[string]string{"README.md": "# Quaygrid payments\n\nPays through https://quaygrid.example.\n", "LICENSE": "Apache License\nVersion 2.0"}},
		{"licensed folder that uses the project", "", map[string]string{"README.md": title, "LICENSE": moss, "pay.js": "import { cart } from '../../../src/cart'\n"}},
		{"changelog without a licence", "", map[string]string{"README.md": title, "CHANGELOG.md": "1.0"}},
		{"readme alone", "", map[string]string{"README.md": title + "MIT License\n"}},
		{"package of the project", "", map[string]string{"README.md": title, "LICENSE": moss, "package.json": ownPackage}},
		{"own licence", "", map[string]string{"README.md": title, "LICENSE": "Copyright (c) 2021 Harbor Trading Ltd."}},
		{"fork with the author's licence", "", map[string]string{"README.md": title + "Forked from the project above.\n", "LICENSE": moss}},
		{"main file by the licensed author", licensedMainReason, map[string]string{"license.txt": moss, "quaygrid.js": "// quaygrid v3.0 - Copyright (c) 2012 Ada Moss\n// A replacement for text fields.\n"}},
		{"main file by somebody else", "", map[string]string{"license.txt": moss, "quaygrid.js": "start();\n"}},
	} {
		const page = "web/static/quaygrid/popups/insert.html"
		project := houseProject(page, "<p>x</p>")
		for name, text := range test.files {
			project["web/static/quaygrid/"+name] = text
		}
		if reason := reasonFor(t, project, page); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
		project["web/static/own.html"] = "<p>x</p>"
		if reason := reasonFor(t, project, "web/static/own.html"); reason != "" {
			t.Errorf("%s: the page beside the folder got %q", test.name, reason)
		}
	}
}

func TestShortThirdPartyFolderName(t *testing.T) {
	const file = "3party/sorting/sort.cc"
	if reason := reasonFor(t, houseProject(file, "// Copyright (c) 2003 Ada Moss\nint size;\n"), file); reason != upstreamReason {
		t.Errorf("library: got %q", reason)
	}
	if reason := reasonFor(t, houseProject("3party/chat.js", "window.Chat('boot');\n"), "3party/chat.js"); reason != "" {
		t.Errorf("own wrapper: got %q", reason)
	}
	const contributed = "src/3-party/escrow.ts"
	if reason := reasonFor(t, houseProject(contributed, "/* Copyright (c) 2015 Ada Moss */\nexport const parties = 3;\n"), contributed); reason != "" {
		t.Errorf("escrow between three parties: got %q", reason)
	}
}

func TestUnservedPages(t *testing.T) {
	const file = "web/templates/style-input/full.html"
	for _, test := range []struct{ name, text, readme, want string }{
		{"stated by the readme", "<p>x</p>", "These files won't be served to users so their size does not matter.", unservedReason},
		{"stated about a request", "<p>x</p>", "The v0 routes are not served.", ""},
		{"stated until a condition", "<p>x</p>", "These pages are not served to users until they confirm.", ""},
		{"condition on the next line", "<p>x</p>", "These pages are not served to users\nuntil they confirm.", ""},
		{"stated about a role", "<p>x</p>", "These pages are not visible to customers without the staff role.", ""},
		{"rendered by a server", "<p>x</p>", "These templates are never served directly to browsers; Django renders them.", ""},
		{"mailed", "<p>x</p>", "These files are not served to browsers; they are mailed to customers.", ""},
		{"stated about search", "<p>x</p>", "These pages are not shown to search engines.", ""},
		{"placeholder title", "<html><head><title>Lorem ipsum dolor</title></head></html>", "", fillerReason},
		{"placeholder text in a page", "<html><head><title>Offers</title></head><p>Lorem ipsum dolor</p></html>", "", ""},
	} {
		project := houseProject(file, test.text)
		project["web/templates/style-input/readme.txt"] = test.readme
		if reason := reasonFor(t, project, file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

// The manifest of most projects names no author.
func TestHolderWithoutDistinctiveName(t *testing.T) {
	const file = "web/js/vendor/query-3.3.1/query-3.3.1.js"
	const banner = "/*!\n * Query Library v3.3.1\n * Copyright JS Foundation and other contributors\n * Released under the MIT license\n */\nvar state = 1;\n"
	if reason := reasonFor(t, houseProject(file, banner), file); reason != upstreamReason {
		t.Errorf("got %q", reason)
	}
}

func TestRootReadmeAboutSources(t *testing.T) {
	project := houseProject("index.html", "<p>x</p>")
	project["README.md"] = "The source files are not served to users. Run the build first."
	if reason := reasonFor(t, project, "index.html"); reason != "" {
		t.Errorf("got %q", reason)
	}
}

func TestOwnPagesBesideOwnLibraries(t *testing.T) {
	const own = "Copyright (c) 2021 Harbor Trading Ltd."
	for _, test := range []struct {
		name, page string
		files      map[string]string
	}{
		{"widget of the company", "web/kits/widget/demo.html", map[string]string{"web/kits/widget/license.txt": own, "web/kits/widget/widget.js": "/* widget v2.0 - " + own + " */\n"}},
		{"plugin of the project", "plugins/checkout/install.html", map[string]string{
			"plugins/checkout/readme.html": "<h1>Harbor-shop checkout</h1><a href=\"https://harbor-shop.example\">home</a> <p>License: MIT</p>", "plugins/checkout/changelog.html": "2.0",
			"plugins/checkout/checkout.js": "/*\n * Author: Ada Moss\n * License: MIT\n * Website: https://harbor-shop.example\n * Version: 2.0.0\n */\n"}},
		{"licences of a release", "public/licenses/harbor-shop-2.0.0.html", nil},
		{"font of the project", "web/fonts/harbor-sans/demo.html", map[string]string{"web/fonts/harbor-sans/README.md": "# Harbor Sans\n\nhttps://harbor-sans.example\n", "web/fonts/harbor-sans/LICENSE": "SIL Open Font License"}},
	} {
		if reason := reasonFor(t, withFiles(houseProject(test.page, "<p>x</p>"), test.files), test.page); reason != "" {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestTeamPackagesWithAnOrigin(t *testing.T) {
	const file = "apps/billing/src/page.html"
	for _, test := range []struct{ name, workspaces, readme, want string }{
		{"vendored", "[]", "Vendored from https://github.com/adamoss/quaygrid.", statedFolderReason},
		{"package of the workspace", `["apps/*"]`, "Vendored from https://github.com/adamoss/quaygrid.", ""},
		{"moved from an old repository", "[]", "Imported from https://bitbucket.org/oldteam/billing with its full history.", ""},
		{"design file", "[]", "Copied from https://www.figma.com/file/abc by hand.", ""},
		{"starting point", "[]", "Copied from https://ui.shadcn.com, change them as you like.", ""},
		{"owned since", "[]", "Copied from https://github.com/adamoss/quaygrid. We own these components now.", ""},
	} {
		project := withFiles(houseProject(file, "<p>x</p>"), map[string]string{
			"package.json": `{"name":"harbor-shop","workspaces":` + test.workspaces + `}`, "apps/billing/README.md": test.readme,
		})
		if reason := reasonFor(t, project, file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestOwnFilesInADocumentedFolder(t *testing.T) {
	const notice = "Copyright (c) 2012 Ada Moss"
	for _, test := range []struct{ name, folder, text, want string }{
		{"page added to a template", "docs", "<p>x</p>", ""},
		{"page of the template", "docs", "<!-- " + notice + " -->\n<p>x</p>", documentsReason},
		{"plugin of the project", "plugins/quaygrid", "<p>x</p>", ""},
		{"library folder", "web/static/quaygrid", "<p>x</p>", documentsReason},
	} {
		file := test.folder + "/index.html"
		project := withFiles(houseProject(file, test.text), map[string]string{
			test.folder + "/README.md": "# Quaygrid theme\n\nhttps://github.com/adamoss/quaygrid\n", test.folder + "/LICENSE": notice,
		})
		if reason := reasonFor(t, project, file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestCopiesThatTheTeamChanged(t *testing.T) {
	const (
		page   = "web/static/quaygrid/popup.html"
		copied = "Copied from https://github.com/adamoss/quaygrid"
		record = "Name: quaygrid\nURL: https://quaygrid.example/\n"
		title  = "# Quaygrid\n\nhttps://github.com/adamoss/quaygrid\n"
	)
	for _, test := range []struct{ name, document, text, want string }{
		{"modified", "README.md", copied + " and modified to support our checkout.", ""},
		{"heavily modified", "README.md", copied + ".\nHeavily modified: the toolbar is rewritten for our shop.", ""},
		{"customized", "README.md", copied + ", then customized for our shop.", ""},
		{"own fixes", "README.md", copied + " with our own fixes.", ""},
		{"edited in place", "README.md", copied + ". Edit the files here directly.", ""},
		{"unmodified", "README.md", copied + ", unmodified.", statedFolderReason},
		{"not modified", "README.md", copied + ". It was not modified. Do not edit the files here directly.", statedFolderReason},
		{"record with changes", "README.chromium", record + "Local Modifications:\nRewrote the popups\n", ""},
		{"record without changes", "README.chromium", record + "Local Modifications: None\n", statedFolderReason},
		{"record with an empty field", "README.chromium", record + "Local Modifications:\nN/A\n", statedFolderReason},
		{"record about a modified copy", "README.chromium", record + "Description: Modified for our shop.\n", ""},
		{"readme of a library", "README.md", title, documentsReason},
		{"changed library", "README.md", title + "Modified for our shop, edit freely.\n", ""},
	} {
		project := withFiles(houseProject(page, "<p>x</p>"), map[string]string{"web/static/quaygrid/" + test.document: test.text})
		if strings.HasPrefix(test.text, title) {
			project["web/static/quaygrid/LICENSE"] = "Copyright (c) 2012 Ada Moss"
		}
		if reason := reasonFor(t, project, page); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestLateFileThatUsesTheProject(t *testing.T) {
	const folder = "web/static/quaygrid/"
	project := houseProject(folder+"popup.html", "<p>x</p>")
	project[folder+"README.md"] = "# Quaygrid\n\nhttps://github.com/adamoss/quaygrid\n"
	project[folder+"LICENSE"] = "Copyright (c) 2012 Ada Moss"
	for index := range 14 {
		project[fmt.Sprintf("%sa%02d.js", folder, index)] = plainCode
	}
	if reason := reasonFor(t, project, folder+"popup.html"); reason != documentsReason {
		t.Errorf("library: got %q", reason)
	}
	project[folder+"pay.js"] = "import { cart } from '../../../src/cart'\n"
	if reason := reasonFor(t, project, folder+"popup.html"); reason != "" {
		t.Errorf("late import: got %q", reason)
	}
	delete(project, folder+"pay.js")
	for index := range maxLibraryFiles {
		project[fmt.Sprintf("%sb%03d.js", folder, index)] = plainCode
	}
	if reason := reasonFor(t, project, folder+"popup.html"); reason != "" {
		t.Errorf("too large to read: got %q", reason)
	}
}
