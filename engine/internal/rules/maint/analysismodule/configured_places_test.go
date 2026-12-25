package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestScriptsOfABuildNameWhatTheyLoad(t *testing.T) {
	const stubs = "const stubs = path.resolve(__dirname, 'src/stubs');\n"
	const loaders = "resolveLoader: { modules: ['node_modules', ownLoaders] },\n"
	for name, example := range map[string]struct {
		target, by, text string
		named            bool
	}{
		"start of a name":             {"config/env.local.js", "build/copy.js", "let config = require('../config/env.' + stage);", true},
		"start of a name, filled in":  {"config/env.local.js", "build/copy.js", "let config = require(`../config/env.${stage}`);", true},
		"start of another name":       {"config/common.js", "build/copy.js", "let config = require('../config/env.' + stage);", false},
		"path that is only read":      {"config/env.local.js", "build/copy.js", "let text = read('../config/env.' + stage);", false},
		"folder in a variable":        {"app/src/stubs/orders.ts", "app/vite.config.ts", stubs + "alias(`${stubs}/orders.ts`)", true},
		"folder added to a name":      {"app/src/stubs/orders.ts", "app/vite.config.ts", stubs + "alias(stubs + '/orders.ts')", true},
		"folder joined to a name":     {"app/src/stubs/orders.ts", "app/vite.config.ts", stubs + "alias(path.join(stubs, 'orders.ts'))", true},
		"same name in another folder": {"app/src/views/orders.ts", "app/vite.config.ts", stubs + "alias(`${stubs}/orders.ts`)", false},
		"no configuration":            {"app/src/stubs/orders.ts", "app/src/main.ts", stubs + "show(`${stubs}/orders.ts`)", false},
		"own loader":                  {"build/loaders/locales-loader.js", "build/pack.ts", loaders + "rules: [{ loader: 'locales-loader' }]", true},
		"own loader in a list":        {"build/loaders/locales-loader.js", "build/pack.ts", loaders + "rules: [{ use: ['cache', 'locales-loader'] }]", true},
		"installed loader":            {"build/loaders/locales-loader.js", "build/pack.ts", "rules: [{ loader: 'locales-loader' }]", false},
	} {
		reason := explained(example.target, map[string]string{example.by: example.text})
		if named := strings.HasPrefix(reason, example.by+":"); named != example.named {
			t.Errorf("%s: reason = %q", name, reason)
		}
	}
}

func TestScriptOfACommandThatTheScanLeavesOut(t *testing.T) {
	project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(map[string]string{
		"/repo/package.json":  `{"scripts":{"release":"npm test && node --trace-warnings build/copy.js --env prod"}}`,
		"/repo/build/copy.js": "const rows = require('../src/rows');\nconst config = require('../config/env.' + stage);",
	}, true)}
	files := []string{"config/env.local.js", "config/common.js", "src/rows.js", "src/total.js"}
	findings := make([]*rule.Finding, len(files))
	for index, file := range files {
		findings[index] = rule.NewFinding(file, 1, 1, "unreferenced-file", "message")
	}
	explainMentionedFiles(project, append([]string{"package.json"}, files...), findings, nil)
	for index, named := range []bool{true, false, true, false} {
		if reason := findings[index].String("contextualReason"); strings.HasPrefix(reason, "build/copy.js:") != named {
			t.Errorf("%s: reason = %q", files[index], reason)
		}
	}
}

func TestNextSiteWithoutAManifest(t *testing.T) {
	inventory := map[string]bool{"package.json": true, "site/next.config.mjs": true}
	for file, loaded := range map[string]bool{
		"site/mdx-components.tsx": true, "site/src/mdx-components.tsx": true, "site/src/lib/mdx-components.tsx": false,
		"other/mdx-components.tsx": false, "site/total.tsx": false,
	} {
		if inNextSite(file, inventory) != loaded {
			t.Errorf("%s: loaded = %v", file, !loaded)
		}
	}
}

func TestPackageReachOfFoldersAndThroughOtherPackages(t *testing.T) {
	project := scannedProject{root: "/repo", fileSystem: vfstest.FromMap(map[string]string{
		"/repo/app/package.json":  `{"name":"app","devDependencies":{"command":"1"},"dependencies":{"@shop/common":"file:../common/dist","react":"19"}}`,
		"/repo/cli/package.json":  `{"name":"command","dependencies":{"loader":"1"},"devDependencies":{"checks":"1"}}`,
		"/repo/load/package.json": `{"name":"loader"}`,
		"/repo/lint/package.json": `{"name":"checks"}`,
	}, true)}
	reach := packageReach(project, []string{"app/package.json", "cli/package.json", "lint/package.json", "load/package.json"})()
	if !reach.Uses("app", "load") || reach.Uses("load", "app") || reach.Uses("app", "lint") {
		t.Error("app uses the loader through the command, and not what the command is checked with")
	}
	for specifier, want := range map[string]string{"@shop/common/lib/total": "lib/total", "@shop/common": "", "react/jsx-runtime": ""} {
		if below, isLocal := reach.OfLocalPackage(specifier); isLocal != (want != "") || isLocal && below != want {
			t.Errorf("%s: %q, %v", specifier, below, isLocal)
		}
	}
}

func TestFilesThatOnlyHoldTypes(t *testing.T) {
	resolve := maintinputs.CreateResolver(vfstest.FromMap(map[string]string{"/repo/order.ts": ""}, true), "/repo", []string{"order.ts"}, nil, nil)
	for text, only := range map[string]bool{
		"export interface Order {}": true,
		"import type { Row } from './row';\nexport type Order = Row;\nexport {};": true,
		"export interface Order {}\nmodule.exports = model('Order');":             false,
		"export interface Order {}\nexport * from './total';":                     false,
		"export const total = 1;":                                                 false,
		"":                                                                        false,
	} {
		if usage := collectModuleUsage(createSourceFile("/repo/order.ts", text), "order.ts", resolve); usage.OnlyTypes != only {
			t.Errorf("%q: only types = %v", text, usage.OnlyTypes)
		}
	}
}
