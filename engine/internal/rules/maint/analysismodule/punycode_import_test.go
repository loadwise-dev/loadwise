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
	const bare = "import codec from 'punycode'; "
	for _, sample := range []struct {
		file, code, manifest string
		contextual           bool
	}{
		{ui, bare, app, true},
		{"mobile/address.ts", bare, app, true},
		{ui, "import codec from 'node:punycode'; ", app, false},
		{ui, "const codec = require('punycode'); ", app, false},
		{ui, bare + "import 'node:fs'; ", app, false},
		{ui, bare, `{"dependencies":{"react-native":"1"}}`, false},
		{ui, bare, `{"dependencies":{"punycode":"2"}}`, false},
		{"server/index.ts", bare, app, false},
	} {
		source := sample.code + "export const label = codec.toUnicode(input);"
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
