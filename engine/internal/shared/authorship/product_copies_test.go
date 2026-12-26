package authorship

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

const (
	mxGraphNotice  = "/**\n * Copyright (c) 2006-2015, JGraph Ltd\n */\n"
	codeigniterDoc = "<?php\n/**\n * CodeIgniter\n *\n * An open source application development framework for PHP\n *\n * @package\tCodeIgniter\n */\n"
	codeMirrorNote = "// CodeMirror, copyright (c) by Marijn Haverbeke and others\n// Distributed under an MIT license\n"
)

func copyOf(t *testing.T, project map[string]string, file string) string {
	t.Helper()
	reason := reasonFor(t, project, file)
	name, found := strings.CutPrefix(reason, "This file is part of a copy of ")
	if !found {
		return ""
	}
	name, _, _ = strings.Cut(name, ". Check")
	return name
}

func TestProductCopies(t *testing.T) {
	drawio := map[string]string{
		"web/flow/js/diagramly/EditorUi.js":      mxGraphNotice + "var EditorUi;",
		"web/flow/js/diagramly/graphml/Plain.js": "function Codec() {}",
		"web/flow/js/team/panel.js":              "function panel() {}",
		"web/flow/shapes/mxArrow.js":             "function arrow() {}",
		"web/flow/plugins/ledger.js":             "function ledger() {}",
	}
	editor := map[string]string{
		"web/editor/ueditor.all.js":           "/*!\n * ueditor\n * version: 2.0.0\n */run();",
		"web/editor/dialogs/internal.js":      "(function () {})();",
		"web/editor/dialogs/link/link.js":     "function link() {}",
		"web/editor/dialogs/link/link.js.php": "<?php run();",
		"web/editor/dialogs/ledger/ledger.js": "run();",
		"src/a.js":                            "a();",
		"src/b.js":                            "b();",
	}
	for _, test := range []struct {
		name, file, text, want string
		project                map[string]string
	}{
		{name: "banner", file: "web/lib/graph/mxGraph.js", text: mxGraphNotice + "function mxGraph() {}", want: "draw.io"},
		{name: "banner below a guard", file: "system/core/Input.php", text: "<?php if (!defined('BASEPATH')) exit;\n/**\n * @package\tCodeIgniter\n */\nclass Input {}", want: "CodeIgniter"},
		{name: "application file with the framework's banner", file: "application/controllers/Welcome.php", text: codeigniterDoc},
		{name: "comment that mentions the product", file: "src/codemirror.js", text: "// We wrap CodeMirror, copyright (c) by Marijn Haverbeke and others, here.\nrun();"},
		{name: "header that lists what the file needs", file: "src/rows.js", text: "/*\n * Rows of the ledger. Requires:\n *   jQuery UI 1.10.0 (http://jqueryui.com)\n */\nrun();"},
		{name: "a team's own Smarty plugin", file: "plugins/function.ledger.php", text: "<?php\n/**\n * Smarty plugin\n * @package Smarty\n */\nfunction smarty_function_ledger() {}"},
		{name: "team configuration of a product", file: "web/ckeditor/config.js", text: "/**\n * @license Copyright (c) 2003-2020, CKSource - Frederico Knabben.\n */\n"},
		{name: "changed copy", file: "src/python.js", text: "// CodeMirror, copyright (c) by Marijn Haverbeke and others\n// Modified by us for ledgers\n"},
		{name: "TypeScript written after a product", file: "src/python.ts", text: codeMirrorNote},
		{name: "a mode the team builds on its own module", file: "src/javascript.js", text: codeMirrorNote + "var words = require(\"./words\");"},
		{name: "a copy that the team signed with its repository", file: "vendor/codemirror.js", text: codeMirrorNote + "var about = 'https://github.com/harbor-trading/shop';"},
		{name: "a folder of overrides", file: "src/vendor-overwrites/matchbrackets.js", text: codeMirrorNote},
		{name: "a plugin titled after jQuery UI", file: "src/rows.js", text: "/*\n * jQuery UI Rows 1.0.0\n */\nrun();"},
		{name: "framework class named like configuration", file: "system/core/Config.php", text: codeigniterDoc, want: "CodeIgniter"},
		{name: "code without a banner", file: "js/lib/UPNG.js", text: "var UPNG = {};\nUPNG.encode = function () {};", want: "UPNG.js"},
		{name: "file name alone", file: "js/lib/UPNG.js", text: "export const sizes = [];"},
		{name: "version constant", file: "js/d3.js", text: "!function() {\n  var d3 = {\n    version: \"3.4.8\"\n  };\n}();", want: "D3"},
		{name: "unbannered file of a copy folder", file: "web/flow/js/diagramly/graphml/Plain.js", want: "draw.io", project: drawio},
		{name: "another folder of the same layout", file: "web/flow/shapes/mxArrow.js", want: "draw.io", project: drawio},
		{name: "team folder inside a copy", file: "web/flow/js/team/panel.js", project: drawio},
		{name: "team plugin inside a copy", file: "web/flow/plugins/ledger.js", project: drawio},
		{name: "a plugin a team wrote for an editor, with the editor's header", file: "editor/plugins/ledger/plugin.js", text: "/**\n * @license Copyright (c) 2003-2016, CKSource - Frederico Knabben. All rights reserved.\n */\nrun();"},
		{name: "a mode a team wrote, with the header of the mode it started from", file: "web/mode/ledger/ledger.js", text: codeMirrorNote + "run();"},
		{name: "a comment of the team in another script", file: "vendor/brace-fold.js", text: codeMirrorNote + "// \u76f4\u63a5\u4e0b\u8f7d\nfold();"},
		{name: "a string in another script", file: "vendor/brace-fold.js", text: codeMirrorNote + "var label = '\u76f4';", want: "CodeMirror"},
		{name: "a note signed by the project", file: "system/libraries/Email.php", text: codeigniterDoc + "// Shop: a longer boundary.\n"},
		{name: "a word of the product that is the project's name", file: "system/libraries/Email.php", text: codeigniterDoc + "// The shop sends mail.\n", want: "CodeIgniter"},
		{name: "a viewer page the team edits", file: "web/pdfjs/web/viewer.js", text: "/* Copyright 2012 Mozilla Foundation */\nrun();"},
		{name: "a server script added to a copied editor", file: "web/editor/dialogs/link/link.js.php", text: "<?php run();", project: editor},
		{name: "a dialog a team added to a copied editor", file: "web/editor/dialogs/ledger/ledger.js", text: "run();", project: editor},
		{name: "a dialog of a copied editor", file: "web/editor/dialogs/link/link.js", want: "UEditor", project: editor},
	} {
		project := test.project
		if project == nil {
			project = houseProject(test.file, test.text)
		}
		if got := copyOf(t, project, test.file); got != test.want {
			t.Errorf("%s: copy of %q, want %q", test.name, got, test.want)
		}
	}
}

// The script that proves an editor is minified, which the list of a project's files can leave out.
func TestCopyProvenByAnUnlistedFile(t *testing.T) {
	disk := map[string]string{
		"/shop/web/editor/ueditor.all.min.js":   "/*!\n * ueditor\n * version: 2.0.0\n */!function(){}();",
		"/shop/web/editor/dialogs/internal.js":  "(function () {})();",
		"/shop/web/editor/dialogs/link/link.js": "function link() {}",
		"/shop/src/a.js":                        "a();", "/shop/src/b.js": "b();",
	}
	listed := []string{"web/editor/dialogs/internal.js", "web/editor/dialogs/link/link.js", "src/a.js", "src/b.js"}
	judge := NewJudge(vfstest.FromMap(disk, true), "/shop", func() []string { return listed })
	if reason := judge.Reason("web/editor/dialogs/link/link.js"); !strings.Contains(reason, "copy of UEditor") {
		t.Errorf("dialog of a copied editor: %q", reason)
	}
}

func TestProjectThatIsTheProduct(t *testing.T) {
	const file, text = "lib/brace-fold.js", codeMirrorNote + "fold();"
	for name, other := range map[string][2]string{
		"package name": {"package.json", `{"name":"codemirror"}`},
		"plugin":       {"package.json", `{"name":"vue-codemirror-plugin"}`},
		"organisation": {"package.json", `{"name":"fold","repository":"github:codemirror/fold"}`},
		"readme title": {"README.md", "# CodeMirror 5\n"},
		"composer":     {"composer.json", `{"name":"codemirror/fold"}`},
	} {
		project := houseProject(file, text)
		project[other[0]] = other[1]
		if got := copyOf(t, project, file); got != "" {
			t.Errorf("%s: copy of %q in the product's own project", name, got)
		}
	}
	// A renamed fork holds little else.
	fork := map[string]string{"lib/a.js": text, "lib/b.js": text, "lib/c.js": text, "lib/d.js": text}
	if got := copyOf(t, fork, "lib/a.js"); got != "" {
		t.Errorf("a project of nothing else: copy of %q", got)
	}
}

func TestProductCopiesOfLargeProjectStayCheap(t *testing.T) {
	project := houseProject("system/core/CodeIgniter.php", codeigniterDoc)
	files := []string{}
	for index := range 4000 {
		file := "application/models/Model" + strconv.Itoa(index) + ".php"
		project[file] = "<?php\n/* Copyright (c) 2021 Harbor Trading Ltd. */\nclass Model {}"
		files = append(files, file)
	}
	disk := make(map[string]string)
	inventory := []string{}
	for name, text := range project {
		disk["/shop/"+name] = text
		inventory = append(inventory, name)
	}
	judge := NewJudge(vfstest.FromMap(disk, true), "/shop", func() []string { return inventory })
	started := time.Now()
	for _, file := range files {
		judge.Reason(file)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Errorf("4000 files took %v", elapsed)
	}
}
