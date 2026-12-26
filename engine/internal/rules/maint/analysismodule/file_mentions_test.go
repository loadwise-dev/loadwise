package analysismodule

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// explained runs the search over the texts and returns the reason it gives the target.
func explained(target string, texts map[string]string) string {
	onDisk := map[string]string{"/repo/" + target: "export {}"}
	inventory := []string{target}
	for file, text := range texts {
		onDisk["/repo/"+file] = text
		if file != target {
			inventory = append(inventory, file)
		}
	}
	jskit.SortStrings(inventory)
	finding := rule.NewFinding(target, 1, 1, "unreferenced-file", "message")
	explainMentionedFiles(scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true)}, inventory, []*rule.Finding{finding}, nil)
	return finding.String("contextualReason")
}

func TestFilesNamedOutsideImports(t *testing.T) {
	for name, example := range map[string]struct {
		target, by, text string
	}{
		"worker":                  {"public/scripts/tileWorker.js", "public/scripts/map.js", "const tiles = new Worker('tileWorker.js');"},
		"loader in the import":    {"src/jobs/sum.worker.js", "src/view/total.js", "import Sum from 'web-worker:../jobs/sum.worker'"},
		"actual module":           {"src/flows/Editor.mock.tsx", "src/flows/Editor.test.tsx", "const real = jest.requireActual('src/flows/Editor.mock')"},
		"coffee import":           {"js/photo-contest.tsx", "js/core/gallery.coffee", "import PhotoContest from 'photo-contest'"},
		"plugin setting":          {"plugins/core/http-bounce.js", "config/default.js", "module.exports = { plugins: { 'core/http-bounce': { enabled: true } } }"},
		"webpack loader":          {"loaders/price-list-loader.js", "src/prices.ts", "import prices from '!price-list-loader!./prices.yaml'"},
		"clojurescript require":   {"src/js/components/Query/Query.tsx", "src/cljs/app/query/view.cljs", "[\"/components/Query/Query\" :refer [Menu]]"},
		"site import in a page":   {"website/src/demos/geo-layers.js", "docs/layers/a5.md", "import {Demo} from '@site/src/demos/geo-layers';"},
		"velocity template":       {"web/js/tool-links.js", "web/vm/site.vm", "import { links } from \"/app/js/tool-links.js\""},
		"xhtml script":            {"content/tools.jsx", "content/tools.xhtml", "<script src=\"tools.js\"></script>"},
		"own scheme, one word":    {"resource/setup.mjs", "content/start.js", "load('resource://shop/setup.mjs')"},
		"own scheme":              {"content/lib/errors.mjs", "content/start.js", "load('resource://shop/lib/errors.mjs')"},
		"style sheet plugin":      {"web/vendor/shades.js", "web/css/main.css", "@import 'base';\n@plugin \"../vendor/shades\" {\n}\n"},
		"script loader":           {"web/js/panels/ColorPanel.js", "web/js/boot.js", "loadScript(base + 'js/panels/ColorPanel.js');"},
		"serverless handler":      {"src/lambda/resize.ts", "serverless.yml", "functions:\n  resize:\n    handler: dist/lambda/resize.run\n"},
		"build file":              {"tools/pack.js", "Makefile", "pack:\n\tnode tools/pack.js --all\n"},
		"name filled in":          {"build/rollup.staging.js", "Makefile", "CONFIG=build/rollup.$(TARGET).js\n"},
		"template literal":        {"cli/commands/deploy.js", "cli/run.js", "load(`./commands/${name}.js`)"},
		"nearest copy":            {"api/lib/date-format.ts", "api/jobs/run.json", `{"scripts":["date-format.js"]}`},
		"unread import":           {"src/form/toggle.js", "src/form/index.js", "export Toggle from './toggle'"},
		"after a filled name":     {"ext/lib/wrappers/wrapCart.js", "ext/lib/intercept.js", "wrapWith(`${name}/lib/wrappers/wrapCart`)"},
		"rust include":            {"desktop/src-tauri/src/link_shim.js", "desktop/src-tauri/src/main.rs", `const SHIM: &str = include_str!("link_shim.js");`},
		"test with the same path": {"plugins/queue/amqp_relay.js", "test/plugins/queue/amqp_relay.js", "start('queue/amqp_relay')"},
		"entry pattern":           {"src/jobs/nightly.ts", "tsdown.config.ts", "export default { entry: ['src/main.ts', 'src/jobs/*.ts'] }"},
		"joined folders":          {"ui/addons/chat/src/web/index.tsx", "ui/bundle.config.js", "entry(path.join(addon, 'src', 'web', 'index.tsx'))"},
		"joined from a build":     {"pkgs/convert/src/convert-lambda.js", "pkgs/infra/lib/stack/convert.ts", "entry: path.join(__dirname, '..', '..', '..', '..', 'convert', 'src', 'convert-lambda.js')"},
		"pattern in a glob call":  {"src/plugins/menu/index.tsx", "tools/collect.mts", "const found = globSync([\n  'src/plugins/*.{js,ts}',\n  'src/plugins/*/index.{js,ts,tsx}',\n]);"},
		"names and folder":        {"edge/handlers/geo-redirect.ts", "edge/publish.js", "const FOLDER = 'handlers';\nconst NAMES = ['auth', 'geo-redirect'];"},
		"linked folder":           {"app/packages/lint-rules/index.js", "app/package.json", `{"devDependencies":{"@acme/lint-rules":"link:packages/lint-rules"}}`},
		"compiler alias":          {"packages/form/src/shared.mock.ts", "packages/form/tsconfig.spec.json", `{"compilerOptions":{"paths":{"@acme/shared":["./src/shared.mock.ts"]}}}`},
		"bundler search path":     {"src/client/features/orders/orderTable/index.js", "src/client/routes/orders.js", "import Table from 'features/orders/orderTable';"},
		"scoped alias":            {"src/widgets/hero-card/index.js", "pages/home.js", "import Hero from '@site/src/widgets/hero-card';"},
		"command in a script":     {"release/pack.js", "release/check.js", "await $`node release/pack.js --quick`;"},
		"plugin by path":          {"plugins/queue/amqp_relay.js", "server/boot.js", "register('queue/amqp_relay')"},
		"component tag":           {"app/components/billing/invoice-row.js", "app/templates/bills.hbs", "<div><Billing::InvoiceRow @row={{row}} /></div>"},
		"curly component":         {"app/components/invoice-row.js", "app/templates/bills.hbs", "{{invoice-row row=row}}"},
		"script tag":              {"site/static/vendor/loader.js", "server/views/page.cshtml", `<script src="static/vendor/loader.js"></script>`},
		"import from the site":    {"docs/snippets/cost-table.jsx", "docs/guide/pricing.mdx", "import { CostTable } from '/snippets/cost-table.jsx'\n\n<CostTable />"},
		"command in a runbook":    {"scripts/backfill.ts", "docs/ops.md", "Then run `npx tsx scripts/backfill.ts`."},
	} {
		if reason := explained(example.target, map[string]string{example.by: example.text, "web/lib/date-format.ts": ""}); !strings.HasPrefix(reason, example.by+":") {
			t.Errorf("%s: reason = %q", name, reason)
		}
	}
	if reason := explained(".agent/flows/review.js", nil); reason != toolFolderReason {
		t.Errorf("a file of a tool folder: %q", reason)
	}
}

func TestNamesThatAreNoUse(t *testing.T) {
	const target = "src/features/cart/cart-totals.ts"
	for name, example := range map[string]struct {
		target, by, text string
	}{
		"prose":                {target, "README.md", "`src/features/cart/cart-totals.ts` adds the prices."},
		"import in a readme":   {target, "README.md", "```js\nimport { sum } from 'src/features/cart/cart-totals.ts'\n```"},
		"comment":              {target, "src/main.ts", "// was src/features/cart/cart-totals.ts\n"},
		"trailing comment":     {target, "ci.yml", "run: test # not src/features/cart/cart-totals.ts"},
		"mock":                 {target, "src/cart.test.ts", "vi.mock('@/features/cart/cart-totals');"},
		"suite title":          {target, "src/cart.test.ts", "const area = 'cart';\ndescribe('cart-totals', run);"},
		"relative import":      {target, "src/features/other/view.ts", "import x from './cart/cart-totals';"},
		"itself":               {target, target, "log('src/features/cart/cart-totals.ts')"},
		"changelog":            {target, "CHANGELOG.md", "npx tsx src/features/cart/cart-totals.ts"},
		"lint override":        {target, ".eslintrc.json", `{"overrides":[{"files":["src/features/cart/cart-totals.ts"]}]}`},
		"compiler list":        {target, "tsconfig.json", `{"include":["src/features/cart/cart-totals.ts"]}`},
		"long compiler list":   {target, "tsconfig.json", `{"files":[` + strings.Repeat("\"src/a.ts\",\n", 80) + `"src/features/cart/cart-totals.ts"]}`},
		"exclusion":            {target, "sonar.yml", "exclusions:\n  - src/a.ts\n  - src/features/cart/cart-totals.ts\n"},
		"negation":             {target, "jest.config.js", "module.exports = { from: ['!src/features/cart/cart-totals.ts'] }"},
		"report location":      {target, "report.json", `{"at":"src/features/cart/cart-totals.ts:12"}`},
		"class name":           {target, "src/view.tsx", `const row = <b className="cart-totals" />;`},
		"route":                {"src/pages/account/settings.tsx", "src/menu.ts", "go('/account/settings')"},
		"element id":           {target, "src/view.tsx", "import x from '@/features/cart';\nopen(x, 'cart-totals')"},
		"coffee comment":       {"js/photo-contest.tsx", "js/core/gallery.coffee", "# import PhotoContest from 'photo-contest'"},
		"dependency":           {"polyfills/@acme/socket-pool/index.ts", "package.json", `{"dependencies":{"@acme/socket-pool":"^1.0.0"}}`},
		"joined elsewhere":     {target, "src/main.ts", "load(path.join(__dirname, '..', 'cart-totals.ts'))"},
		"joined other folder":  {target, "src/main.ts", "load(path.join(__dirname, '..', 'price', 'cart-totals.ts'))"},
		"pattern in no call":   {target, "src/main.ts", "const shown = 'src/features/cart/*.ts'"},
		"pattern in a test":    {target, "src/cart.test.ts", "globSync('src/features/cart/*.ts').forEach(check)"},
		"left out of a glob":   {target, "tools/list.ts", "globSync(['src/*.ts', '!src/features/cart/*.ts'])"},
		"other extensions":     {target, "tools/list.ts", "globSync('src/features/cart/*.{css,vue}')"},
		"folder":               {"src/cart/index.ts", "check.js", "walk(path.join(root, 'src', 'cart'))"},
		"message":              {target, "src/main.ts", "fail(`cannot read it, see src/features/cart/cart-totals.ts`)"},
		"property key":         {target, "src/main.ts", "run('cart', totals['cart-totals'])"},
		"lint pattern":         {target, "eslint.config.js", "export default [{ files: ['src/features/cart/*.ts'] }]"},
		"excluded pattern":     {target, "vite.config.ts", "const exclude = ['src/features/cart/*.ts']"},
		"commented command":    {target, "docs/ops.md", "```sh\n# node src/features/cart/cart-totals.ts\n```"},
		"shadowed require":     {"src/items.js", "src/main.js", "function run(require) { require('./items') }"},
		"filled address":       {"src/account/userSettings.js", "src/menu.js", "open(`${host}/account/userSettings`)"},
		"unknown folder":       {"src/lost.js", "src/write.js", "save(`${target}/${name}.js`)"},
		"deep pattern":         {"lost.ts", "vite.config.ts", "const entry = ['**/*.ts']"},
		"other project":        {target, "sizes.json", `["a/b/c/web/features/cart/cart-totals.ts"]`},
		"package path":         {"app/services/l10n.js", "src/main.ts", "import a from 'some-l10n/services/l10n'"},
		"scoped path":          {"src/shared/types.ts", "src/main.ts", "import a from '@acme/shared/types'"},
		"checked folder":       {"src/main/index.js", "ci.yml", "paths:\n  - src/main\n"},
		"test project":         {"services/pull/src/activities.ts", "kit/run.test.ts", "write(join(folder, 'src', 'activities.ts'))"},
		"common name":          {"src/cart/utils.ts", "src/menu.ts", "const tabs = ['utils', 'cart'];"},
		"property":             {"src/cart/worker.ts", "src/cart/main.ts", "start(job.worker, worker.js)"},
		"same path elsewhere":  {"web/src/lib/date-format.ts", "api/run.yml", "script: src/lib/date-format.ts"},
		"remote address":       {target, "src/view.ts", "open('https://example.com/src/features/cart/cart-totals.ts')"},
		"another package's":    {"web/lib/date-format.ts", "api/main.js", "run('lib/date-format.js')"},
		"output with an id":    {target, "src/write.js", "save(`./reports/${name}.ts`)"},
		"commented template":   {"app/components/invoice-row.js", "app/templates/bills.hbs", "{{!-- <InvoiceRow /> --}}"},
		"other namespace":      {"app/components/invoice-row.js", "app/templates/bills.hbs", "<Billing::InvoiceRow />"},
		"file beside its like": {"src/cart/index.ts", "src/other/list.json", `["index.ts"]`},
	} {
		texts := map[string]string{example.by: example.text, "api/src/lib/date-format.ts": "", "api/lib/date-format.ts": ""}
		if reason := explained(example.target, texts); reason != "" {
			t.Errorf("%s: reason = %q", name, reason)
		}
	}
}

func TestNamesOfAModuleWithTwoFiles(t *testing.T) {
	for name, example := range map[string]struct {
		target, by, text string
		named            bool
	}{
		"unread import":            {"src/form/toggle.js", "src/form/index.ts", "export Toggle from './toggle'", false},
		"unread import, extension": {"src/form/toggle.js", "src/form/index.ts", "export Toggle from './toggle.js'", true},
		"other extension":          {"src/form/toggle.ts", "src/form/index.ts", "export Toggle from './toggle.js'", false},
		"path from the root":       {"src/form/toggle.js", "boot.js", "register('src/form/toggle')", false},
		"root path, extension":     {"src/form/toggle.js", "boot.js", "register('src/form/toggle.js')", true},
		"compiled name":            {"src/form/toggle.ts", "boot.js", "register('src/form/toggle.js')", false},
		"alias":                    {"src/form/toggle.js", "src/main.js", "import Toggle from '@/form/toggle';", false},
		"handler":                  {"src/form/toggle.js", "serverless.yml", "handler: src/form/toggle.run\n", false},
		"after a filled name":      {"ext/lib/form/toggle.js", "ext/main.js", "wrap(`${name}/ext/lib/form/toggle`)", false},
		"filled name":              {"src/form/toggle.ts", "src/main.js", "load(`./form/${name}.js`)", false},
		"filled name, extension":   {"src/form/toggle.js", "src/main.js", "load(`./form/${name}.js`)", true},
		"names and folder":         {"src/form/geo-toggle.js", "src/main.js", "const FOLDER = 'form';\nconst NAMES = ['geo-toggle'];", false},
		"component tag":            {"app/components/geo-toggle.js", "app/templates/a.hbs", "<GeoToggle />", false},
		"command":                  {"src/form/toggle.js", "Makefile", "run:\n\tnode src/form/toggle.js\n", true},
	} {
		module := strings.TrimSuffix(strings.TrimSuffix(example.target, ".js"), ".ts")
		reason := explained(example.target, map[string]string{example.by: example.text, module + ".ts": "", module + ".js": ""})
		if (reason != "") != example.named {
			t.Errorf("%s: reason = %q", name, reason)
		}
	}
}

func TestWorkspaceListsLoadNothing(t *testing.T) {
	const target = "packages/shop-front/index.ts"
	long := strings.Repeat("\"packages/another-one\",\n", 60)
	for name, example := range map[string]struct {
		by, text string
		named    bool
	}{
		"workspaces":         {"package.json", `{"workspaces":["packages/a","packages/shop-front"]}`, false},
		"workspace packages": {"package.json", `{"workspaces":{"nohoist":[],"packages":["packages/shop-front"]}}`, false},
		"long list":          {"package.json", `{"workspaces":[` + long + `"packages/shop-front"]}`, false},
		"pnpm":               {"pnpm-workspace.yaml", "packages:\n  - packages/a\n  - 'packages/shop-front'\n", false},
		"lerna":              {"lerna.json", `{"packages":["packages/shop-front"]}`, false},
		"rush":               {"rush.json", `{"projects":[{"packageName":"a","projectFolder":"packages/shop-front"}]}`, false},
		"project map":        {"workspace.json", `{"projects":{"a":"packages/b","shop":"packages/shop-front"}}`, false},
		"project references": {"tsconfig.json", `{"references":[{"path":"packages/shop-front"}]}`, false},
		"linked":             {"package.json", `{"workspaces":["packages/a"],"dependencies":{"shop":"file:packages/shop-front"}}`, true},
		"main":               {"package.json", `{"main":"packages/shop-front"}`, true},
		"alias":              {"tsconfig.json", `{"compilerOptions":{"paths":{"shop":["packages/shop-front"]}}}`, true},
	} {
		if reason := explained(target, map[string]string{example.by: example.text}); (reason != "") != example.named {
			t.Errorf("%s: reason = %q", name, reason)
		}
	}
}

func TestMentionsAreReadOnlyForFindings(t *testing.T) {
	files := entryReadCounter{vfstest.FromMap(map[string]string{"/repo/a.yml": "x: src/lost-file.ts", "/repo/yarn.lock": ""}, true), map[string]int{}}
	project := scannedProject{root: "/repo", fileSystem: files}
	inventory := []string{"a.yml", "src/lost-file.ts", "yarn.lock"}
	known := rule.NewFinding("src/lost-file.ts", 1, 1, "unreferenced-file", "message")
	known.Set("contextualReason", "Known.")
	explainMentionedFiles(project, inventory, []*rule.Finding{known, rule.NewFinding("src/lost-file.ts", 1, 1, "unused-export", "message")}, nil)
	if len(files.reads) != 0 || known.String("contextualReason") != "Known." {
		t.Fatalf("read %v, reason %q", files.reads, known.String("contextualReason"))
	}
	lost := rule.NewFinding("src/lost-file.ts", 1, 1, "unreferenced-file", "message")
	explainMentionedFiles(project, inventory, []*rule.Finding{lost}, nil)
	if lost.String("contextualReason") == "" || files.reads["/repo/a.yml"] != 1 || files.reads["/repo/yarn.lock"] != 0 {
		t.Fatalf("read %v, reason %q", files.reads, lost.String("contextualReason"))
	}
}

func TestPackageReach(t *testing.T) {
	files := map[string]string{
		"/repo/package.json":              `{"name":"root","devDependencies":{"@types/geojson":"7"}}`,
		"/repo/web/package.json":          `{"name":"web","dependencies":{"@acme/kit":"workspace:*","react":"19"},"devDependencies":{"@acme/lint":"workspace:*"}}`,
		"/repo/web/src/esm/package.json":  `{"type":"module"}`,
		"/repo/examples/box/package.json": `{"private":true,"devDependencies":{"vite":"7"}}`,
		"/repo/lint/package.json":         `{"name":"@acme/lint"}`,
		"/repo/kit/package.json":          `{"name":"@acme/kit"}`,
	}
	var inventory []string
	for file := range files {
		inventory = append(inventory, strings.TrimPrefix(file, "/repo/"))
	}
	slices.Sort(inventory)
	reach := packageReach(scannedProject{root: "/repo", fileSystem: vfstest.FromMap(files, true)}, inventory)()
	for _, example := range []struct {
		importer, target string
		want             bool
	}{
		{"web/src/a.ts", "web/src/esm/b.ts", true},
		{"web/src/a.ts", "kit/b.ts", true},
		{"kit/a.ts", "web/b.ts", false},
		{"lint/a.ts", "web/b.ts", false},
		{"web/a.ts", "lint/b.ts", true},
		{"examples/box/src/a.ts", "web/b.ts", false},
		{"examples/box/src/a.ts", "examples/box/b.ts", true},
		{"scripts/a.ts", "lib/b.ts", true},
		{"scripts/a.ts", "web/b.ts", false},
		{"web/a.ts", "scripts/b.ts", false},
	} {
		if got := reach.Loads(reach.PackageOf(example.importer), reach.PackageOf(example.target)); got != example.want {
			t.Errorf("%s loads %s = %v", example.importer, example.target, got)
		}
	}
	for specifier, want := range map[string]bool{"react/jsx-runtime": true, "vite": true, "geojson": true, "components/card": false} {
		if got := reach.Declares(specifier); got != want {
			t.Errorf("the project declares %s = %v", specifier, got)
		}
	}
}
