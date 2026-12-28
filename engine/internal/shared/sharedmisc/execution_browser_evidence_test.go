package sharedmisc_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

func TestBrowserEvidenceOutweighsAToolingFolderOrManifest(t *testing.T) {
	const browser, tooling, unknown = sharedmisc.RuntimeBrowser, sharedmisc.RuntimeCLITooling, sharedmisc.RuntimeUnknown
	const pages = `{"dependencies":{"react":"^19.0.0","react-dom":"^19.0.0"}}`
	const command = `{"bin":"./cli.js","dependencies":{"ink":"^5.0.0","react":"^19.0.0"}}`
	for name, test := range map[string]struct {
		manifest, file, source string
		want                   sharedmisc.ExecutionRuntime
	}{
		"page globals":            {`{}`, "theme/scripts/theme.js", `$(document).on("ready", function () { window.x = 1; });`, browser},
		"shadowed page global":    {`{}`, "tools/a.ts", `import { parse } from "./html"; const document = parse(""); document.title;`, tooling},
		"wrapper with parameters": {`{}`, "scripts/a.js", `(function (window, document) { document.title; })(window, document);`, browser},
		"only an existence test":  {`{}`, "scripts/a.js", `export const isPage = typeof window !== "undefined";`, tooling},
		"module for both sides":   {`{}`, "tools/a.ts", `export const base = typeof window === "undefined" ? "http://a" : window.location.origin;`, tooling},
		"installed page":          {`{}`, "tools/a.js", `const dom = make(); global.window = dom.window; window.title = 1;`, tooling},
		"command library":         {`{}`, "scripts/a.ts", `import { program } from "commander"; window.x = 1;`, tooling},
		"driven page":             {`{}`, "scripts/a.ts", `export const read = (page: any) => page.evaluate(() => document.title);`, tooling},
		"driven page by name":     {`{}`, "scripts/a.ts", `const read = () => document.title; export const run = (page: any) => page.addInitScript(read);`, tooling},
		"query in the page":       {`{}`, "scripts/a.js", `document.evaluate("//a", document, null, 0, null);`, browser},
		"own page":                {`{}`, "scripts/a.ts", `import { JSDOM } from "jsdom"; document.title;`, tooling},
		"writes files":            {`{}`, "scripts/a.js", `const fs = require("fs"); document.title;`, tooling},
		"reads arguments":         {`{}`, "scripts/a.js", `document.title = process.argv[2];`, tooling},
		"react in a page package": {pages, "src/script/Input.tsx", `import { useState } from "react"; export const Input = () => <i />;`, browser},
		"react in a terminal":     {command, "tools/App.tsx", `import { Text } from "ink"; import { useState } from "react"; export const App = () => <i />;`, tooling},
		"source module":           {pages, "src/script/locate.ts", `export function locate() { return 1; }`, browser},
		"script beside sources":   {pages, "scripts/locate.ts", `export function locate() { return 1; }`, tooling},
		"source script that runs": {pages, "src/scripts/check.ts", `export const url = ""; fetch(url);`, tooling},
		"web root":                {`{}`, "app/htdocs/tools/network.js", `"use strict"; return 1;`, browser},
		"browser map":             {`{"bin":{"a":"./a.js"},"browser":{"app":"./src"}}`, "src/themes.js", `export const themes = [];`, unknown},
		"browser map and script":  {`{"bin":{"a":"./a.js"},"browser":{"app":"./src"}}`, "build/b.js", `import fs from "fs"; fs.existsSync("a");`, tooling},
		"browser map and command": {`{"bin":{"a":"./a.js"},"browser":{"app":"./src"}}`, "a.js", `document.title;`, tooling},
	} {
		_, runtime := runtimes(t, map[string]string{"package.json": test.manifest, test.file: test.source})
		if got := runtime(test.file, false); got != test.want {
			t.Errorf("%s: %s, want %s", name, got, test.want)
		}
	}
}
