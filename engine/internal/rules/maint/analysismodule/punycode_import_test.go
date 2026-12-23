package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestBrowserPunycodeImport(t *testing.T) {
	const app = `{"dependencies":{"react-native":"1","punycode":"2"}}`
	const ui = "react/features/display.ts"
	const use = "export const label = codec.toUnicode(input);"
	const bare = "import codec from 'punycode'; " + use
	const web = `{"dependencies":{"react":"1","react-dom":"1","punycode":"2"},"devDependencies":{"vite":"1"}}`
	const view = "src/widgets/label.tsx"
	const react = "import {useMemo} from 'react'; "
	const named = "import {toUnicode} from 'punycode'; "
	const location = "const href = window.location.href; "
	const display = "export function Label(){ " + location + "return <span>{toUnicode(domain(href))}</span>; }"
	const widget = react + named + display
	for _, sample := range []struct {
		file, code, manifest string
		contextual           bool
	}{
		{ui, bare, app, true},
		{"mobile/address.ts", bare, app, true},
		{ui, "import codec from 'node:punycode'; " + use, app, false},
		{ui, "const codec = require('punycode'); " + use, app, false},
		{ui, bare + "import 'node:fs'; ", app, false},
		{ui, bare, `{"dependencies":{"react-native":"1"}}`, false},
		{ui, bare, `{"dependencies":{"punycode":"2"}}`, false},
		{"server/index.ts", bare, app, false},
		{view, widget, web, true},
		{view, react + "import {toUnicode as decode} from 'punycode'; const label = useMemo(() => {" + location + "if (href) return decode(domain(href)); }, []);", web, true},
		{view, widget, `{"dependencies":{"vite":"1","react-dom":"1"}}`, false},
		{view, widget, `{"dependencies":{"react-dom":"1","punycode":"2"}}`, false},
		{view, named + display, web, false},
		{view, react + "import {toUnicode} from 'node:punycode'; " + display, web, false},
		{view, widget + " import 'node:fs';", web, false},
		{view, widget + " import fs from 'fs';", web, false},
		{view, widget + " const window = fakeWindow();", web, false},
		{view, widget + " export const shared = toUnicode(input);", web, false},
		{view, widget + " export {toUnicode};", web, false},
		{view, react + named + "function other(){" + location + "} function format(){return toUnicode(input);}", web, false},
		{view, react + named + "function format(){if (client){" + location + "} return toUnicode(input);}", web, false},
		{view, react + named + "function format(){const href = window?.location.href; return toUnicode(input);}", web, false},
	} {
		source := sample.code
		environment := "fixed"
		options := model.AnalysisOptions{CacheEnvironment: &environment}
		for run, manifest := range []string{sample.manifest, "{}"} {
			files := vfstest.FromMap(map[string]string{"/repo/" + sample.file: source, "/repo/package.json": manifest}, true)
			resolve := maintinputs.CreateResolver(files, "/repo", []string{sample.file}, nil, nil)
			broken, result := AnalyzeSource(files, SourceInput{Root: "/repo", File: sample.file, Text: &source}, resolve, options)
			if broken != nil || (run == 0) != (result.FreshFacts != nil) {
				t.Fatalf("unexpected parse or cache result on run %d", run)
			}
			options.CachedFacts = result.FreshFacts
			count := 0
			for _, finding := range result.Findings {
				if finding.RuleID() == "deprecated-node-api" {
					count++
					if (finding.String("contextualReason") != "") != (sample.contextual && run == 0) {
						t.Errorf("%s %s on run %d: unexpected context", sample.file, sample.code, run)
					}
				}
			}
			if count != 1 {
				t.Errorf("%s: got %d deprecations", sample.code, count)
			}
		}
	}
}
