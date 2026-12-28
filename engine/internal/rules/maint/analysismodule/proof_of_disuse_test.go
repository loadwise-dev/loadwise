package analysismodule

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// reasonWithoutProof is the reason that an unreferenced file gets in a project where src/used.ts imports src/rows.ts.
func reasonWithoutProof(target string, texts map[string]string) string {
	onDisk := map[string]string{"/repo/src/rows.ts": "export const rows = []", "/repo/src/used.ts": "import { rows } from './rows'"}
	inventory := []string{"src/rows.ts", "src/used.ts"}
	for file, text := range texts {
		onDisk["/repo/"+file] = text
		inventory = append(inventory, file)
	}
	usages := []model.ModuleUsage{{DeclarationUsage: model.DeclarationUsage{Imports: []model.ModuleImport{{To: "src/rows.ts"}}}}}
	finding := rule.NewFinding(target, 1, 1, "unreferenced-file", "message")
	explainUnusedFiles(scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true)}, inventory, usages, []*rule.Finding{finding})
	return finding.String("contextualReason")
}

func TestLargeUnusedFilesAreWeighedToo(t *testing.T) {
	padding := "\n/*" + strings.Repeat("x", largeFileBytes) + "*/"
	const code = "export function formatOrderDate() {}"
	for name, example := range map[string]struct {
		texts     map[string]string
		explained bool
	}{
		"dead":          {map[string]string{"src/dates.ts": code + padding}, false},
		"program":       {map[string]string{"src/dates.ts": "start()\n" + code + padding}, true},
		"named by file": {map[string]string{"src/dates.ts": code + padding, "build.json": `{"entry":"src/dates.ts"}`}, true},
		"name written":  {map[string]string{"src/dates.ts": code + padding, "src/page.ts": "formatOrderDate()"}, true},
	} {
		if got := reasonWithoutProof("src/dates.ts", example.texts); (got != "") != example.explained {
			t.Errorf("%s: reason = %q, want one: %v", name, got, example.explained)
		}
	}
}

func TestFilesShownToBeDead(t *testing.T) {
	for name, example := range map[string]struct{ file, text, reason string }{
		"own name":                {"src/dates.ts", "export function formatOrderDate() {}", ""},
		"own single word":         {"src/alerts.ts", "export const alerts = []", ""},
		"named like any host":     {"src/alerts.ts", "export const config = {}", unnamedExportReason},
		"single word of an index": {"api/index.ts", "export const store = new Map()\nexport const queue = []", unnamedExportReason},
		"route handler":           {"src/orders.ts", "export async function getServerSideProps() {}", unnamedExportReason},
		"settings":                {"src/colors.js", "module.exports = { primary: 'red' }", unnamedExportReason},
		"common functions":        {"src/dates.js", "const parseOrderDate = () => {}\nmodule.exports = { parseOrderDate }", ""},
		"host hooks":              {"src/relay.js", "module.exports.title = 'Relay'\nmodule.exports.init = () => {}", unnamedExportReason},
		"unnamed model":           {"src/policy.js", "import { Model } from 'orm'\nexport default Model.extend({})", unnamedExportReason},
		"unnamed, own file name":  {"src/order-totals.ts", "export default () => 1", ""},
		"unnamed data":            {"src/order-samples.ts", "export default [{ id: 1 }]", ""},
		"client re-export":        {"src/list/index.ts", "'use client'\nexport { List } from './List'", ""},
		"unnamed, unused folder":  {"jobs/order-totals.ts", "export default () => 1", unnamedExportReason},
		"unnamed component":       {"jobs/OrderBanner.tsx", "export default () => <hr />", ""},
		"wrapped component":       {"src/x.jsx", "const OrderCard = () => <hr />\nexport default React.memo(OrderCard)", ""},
		"default, unused folder":  {"jobs/totals.ts", "export default class OrderTotals extends Job {}", unusedFolderReason},
		"default, used folder":    {"src/totals.ts", "export default class OrderTotals {}", ""},
		"types":                   {"src/config.ts", "export type Config = { port: number }", ""},
		"re-export":               {"src/list/index.ts", "// The list.\nexport { List } from './List'", ""},
		"imported default":        {"src/list/index.ts", "import List from './List'\nexport default List", ""},
		"re-export for others":    {"src/list/index.ts", "// For external consumers. Do not import this file here.\nexport { List } from './List'", deliberateReason},
		"program":                 {"src/sync.ts", "import { config } from 'env'\nconfig()\nexport const syncAllOrders = () => {}", runsOnLoadReason},
		"program that waits":      {"src/sync.ts", "export const syncAllOrders = async () => {}\nawait syncAllOrders()", runsOnLoadReason},
		"own router":              {"src/orders.ts", "export const orderRouter = Router()\norderRouter.get('/', list)", ""},
		"library setup":           {"src/dates.ts", "import dates from 'dates'\ndates.extend(zones)\nexport const orderDate = () => dates()", ""},
		"plain default":           {"jobs/totals.ts", "export default function useOrderTotals(name) {}", ""},
		"default for a host":      {"jobs/totals.ts", "export default function sendOrderTotals(req, res) {}", unusedFolderReason},
		"plugin":                  {"src/order-cache.ts", "export default plugin(async (app) => { app.cache = 1 })", unnamedExportReason},
		"combined value":          {"src/order-counts.ts", "export default select(getOrders, (orders) => orders.length)", ""},
		"combined calls":          {"src/order-counts.ts", "export default select(orders(), (orders) => orders.length)", ""},
		"named settings":          {"src/order-flags.js", "module.exports = { shipping: true }", unnamedExportReason},
		"unnamed, one word":       {"src/Banner/index.tsx", "export default memo(() => <hr />)", ""},
		"unnamed page":            {"src/Page/index.tsx", "export default memo(() => <hr />)", unnamedExportReason},
		"parts of a store":        {"src/orders.js", "export const getters = {}\nexport const mutations = {}", unnamedExportReason},
		"re-export shared":        {"src/list/index.ts", "// Shared with the desktop application.\nexport { List } from './List'", deliberateReason},
		"layout":                  {"src/Layout.tsx", "export default function Layout() { return <hr /> }", ""},
		"preview":                 {"src/Preview.tsx", "export function Preview() { return <hr /> }", ""},
		"page":                    {"src/Page.jsx", "const Page = () => <hr />\nexport default Page", ""},
		"component":               {"src/card/index.tsx", "export const Component = () => <hr />", ""},
		"component, other name":   {"src/totals.tsx", "export default function Home() { return <hr /> }", ""},
		"layout of a framework":   {"app/orders/layout.tsx", "export default function Layout() { return <hr /> }", unnamedExportReason},
		"start of an application": {"src/App.tsx", "export default function App() { return <hr /> }", unnamedExportReason},
		"layout without markup":   {"src/Layout.ts", "export default function Layout() {}", unnamedExportReason},
		"commented out":           {"src/old.ts", "// export const old = 1", ""},
	} {
		got := reasonWithoutProof(example.file, map[string]string{example.file: example.text, "jobs/other.ts": "export default 1", "jobs/more.ts": "export default 2"})
		if got != example.reason {
			t.Errorf("%s: reason = %q", name, got)
		}
	}
}

func TestNamesWrittenElsewhere(t *testing.T) {
	const target = "src/orders.tsx"
	for name, example := range map[string]struct {
		by, text string
		used     bool
	}{
		"page script":           {"public/orders.html", "<script>bundle.OrderPanel.start()</script>", true},
		"helper in a template":  {"views/orders.erb", `<%= react_component("OrderPanel") %>`, true},
		"tag without an import": {"src/view.jsx", "export const View = () => <OrderPanel />", true},
		"list of names":         {"src/panels.js", "load(['OrderPanel'])", true},
		"global function":       {"src/menu.js", "openOrderPanel()", true},
		"settings":              {"panels.json", `{"panel":"OrderPanel"}`, true},
		"key of settings":       {"locales/en.json", `{"OrderPanel": {"title":"Orders"}}`, false},
		"own declaration":       {"src/view.jsx", "const OrderPanel = () => 1\nexport const View = () => <OrderPanel />", false},
		"other import":          {"src/view.jsx", "import { OrderPanel } from 'panels'\nexport const View = () => <OrderPanel />", false},
		"parameter":             {"src/menu.js", "export const run = (openOrderPanel, more) => openOrderPanel()", false},
		"method":                {"src/menu.js", "api.openOrderPanel()", false},
		"commented block":       {"src/view.jsx", "export const View = () => <b>\n{/*\n<OrderPanel />\n*/}\n</b>", false},
		"type parameter":        {"src/view.ts", "const pick: <OrderPanel extends object>(of: OrderPanel) => void = run", false},
		"generic type":          {"src/view.ts", "const list: Array<OrderPanel> = load()", false},
		"route":                 {"src/menu.js", "go('OrderPanel', id)", false},
		"attribute":             {"src/view.jsx", "export const View = () => <img alt=\"OrderPanel\" />", false},
		"method of a type":      {"src/api.ts", "export interface Api {\n  openOrderPanel(id: number): void\n}", false},
		"typed parameter":       {"src/api.ts", "export const run = (\n  openOrderPanel: Open,\n) => openOrderPanel()", false},
		"test":                  {"src/view.test.js", "vi.mock('./orders', () => ({ 'OrderPanel': 1 }))", false},
		"class of a server":     {"api/Orders.java", `find("OrderPanel")`, false},
		"state setter":          {"src/menu.js", "const [open, openOrderPanel] = useState()\nopenOrderPanel(1)", false},
		"property parameter":    {"src/menu.jsx", "export function Menu({ user = {}, openOrderPanel }) {\n  openOrderPanel(user)\n}", false},
		"nested destructuring":  {"src/menu.js", "const { utils: { openOrderPanel } } = kit\nopenOrderPanel(1)", false},
		"bare arrow parameter":  {"src/menu.js", "run(openOrderPanel => openOrderPanel(1))", false},
		"method with a default": {"src/menu.js", "class Menu {\n  openOrderPanel(id = zero()) {\n    return id\n  }\n}", false},
		"one-line method":       {"src/menu.js", "export default { openOrderPanel(id) { return id } }", false},
		"second variable":       {"src/menu.js", "let a = 1,\n  openOrderPanel = (id) => id;\nopenOrderPanel(a)", false},
		"name only in a text":   {"src/menu.js", "log('const openOrderPanel')\nopenOrderPanel()", true},
		"object that uses it":   {"src/menu.js", "window.tools = { openOrderPanel }\nopenOrderPanel()", true},
		"component with import": {"src/Menu.vue", "<script>\nimport { openOrderPanel } from '@/lib'\nexport default { created() { openOrderPanel() } }\n</script>", false},
		"component without":     {"src/Menu.vue", "<script>\nexport default { created() { openOrderPanel() } }\n</script>", true},
		"markup of a component": {"src/Menu.astro", "---\nconst list = []\n---\n{list.map(({ OrderPanel }) => <OrderPanel />)}", false},
		"snippet":               {"src/Menu.svelte", "{#snippet openOrderPanel(id)}<b>{id}</b>{/snippet}\n{@render openOrderPanel(1)}", false},
		"function of a page":    {"public/orders.html", "<script>\nfunction openOrderPanel(id) {}\nopenOrderPanel(1)\n</script>", false},
		"text of a page":        {"public/orders.html", "<p>function openOrderPanel</p><b onclick=\"openOrderPanel()\">", true},
		"comment, then a use":   {"src/menu.js", "// openOrderPanel()\n/* openOrderPanel()\n */ openOrderPanel()", true},
		"unclosed comment":      {"src/menu.js", "/* start\nopenOrderPanel()", false},
		"pattern with a star":   {"src/menu.js", "load('src/*')\nopenOrderPanel()", true},
		"closed comment before": {"src/menu.js", "/*! shop v1 */(function(){var a=1;openOrderPanel()})()", true},
		"closed page comment":   {"public/orders.html", "<!-- run --><script>openOrderPanel()</script>", true},
		"after closed comments": {"src/menu.js", "/* a */ run(); /* b */ // openOrderPanel()", false},
		"block in a comment":    {"src/menu.js", "// run /* a */ openOrderPanel()", false},
		"page comment in text":  {"src/menu.js", "write('<!--')\nopenOrderPanel()", true},
		"text on the same line": {"src/menu.js", "write('<!--');openOrderPanel()", true},
		"component comment":     {"src/Menu.vue", "<template>\n<!--\n<OrderPanel />\n-->\n</template>", false},
		"prose":                 {"README.md", "`OrderPanel` shows the orders.", false},
	} {
		texts := map[string]string{target: "export const OrderPanel = () => <hr />\nexport function openOrderPanel() {}", example.by: example.text}
		if reason := reasonWithoutProof(target, texts); strings.HasPrefix(reason, example.by+":") != example.used || !example.used && reason != "" {
			t.Errorf("%s: reason = %q", name, reason)
		}
	}
}

// The time for one text has to grow with its length, also when it is a single line or names the export thousands of times
// in places that do not count.
func TestManyUsesThatDoNotCount(t *testing.T) {
	const uses = 20_000
	for name, text := range map[string]string{
		"methods":         strings.Repeat("api.openOrderPanel(value); other(a, b);\n", uses),
		"methods in line": strings.Repeat("api.openOrderPanel(value); other(a, b); ", uses),
		"line comment":    "run(); // " + strings.Repeat("openOrderPanel(value); ", uses),
		"comments":        strings.Repeat("// openOrderPanel(value)\n", uses),
		"comment blocks":  strings.Repeat("/* openOrderPanel(value) */\n", uses),
		"blocks in line":  strings.Repeat("/* openOrderPanel(value) */ ", uses),
		"blocks after //": "// " + strings.Repeat("/* a */ openOrderPanel(value) ", uses),
		"with a query":    strings.Repeat("openOrderPanel(value)\n", uses) + "gql`{ id }`",
	} {
		search := newNameSearch([]*disuseProof{{names: []string{"openOrderPanel"}}})
		start := time.Now()
		if found := search.namesIn("src/menu.js", text); len(found) != 0 {
			t.Errorf("%s: found %v", name, found)
		}
		if took := time.Since(start); took > time.Second {
			t.Errorf("%s: took %v", name, took)
		}
	}
}

func TestTextsAreReadOnce(t *testing.T) {
	files := entryReadCounter{vfstest.FromMap(map[string]string{
		"/repo/src/orders.ts": "export function openOrderPanel() {}", "/repo/src/menu.js": "openOrderPanel()", "/repo/src/Menu.vue": "<script>openOrderPanel()</script>",
	}, true), map[string]int{}}
	finding := rule.NewFinding("src/orders.ts", 1, 1, "unreferenced-file", "message")
	explainUnusedFiles(scannedProject{root: "/repo", fileSystem: files}, []string{"src/Menu.vue", "src/menu.js", "src/orders.ts"}, nil, []*rule.Finding{finding})
	if !strings.HasPrefix(finding.String("contextualReason"), "src/Menu.vue:1 ") || files.reads["/repo/src/menu.js"] != 1 || files.reads["/repo/src/Menu.vue"] != 1 {
		t.Errorf("read %v, reason %q", files.reads, finding.String("contextualReason"))
	}
}

func TestImportsNobodyCouldFollow(t *testing.T) {
	reach := func() rootunused.PackageReach {
		return rootunused.PackageReach{Declares: func(specifier string) bool { return strings.HasPrefix(specifier, "@acme/web") }}
	}
	for specifier, want := range map[string]bool{
		"Store/middlewares": true, "modules/store/middlewares/index": true, "@acme/web/store/middlewares": false,
		"middlewares": false, "@other/middlewares": false, "./store/middlewares": false, "lib/kit/store/middlewares": false,
		"server/middlewares": false,
	} {
		finding := rule.NewFinding("src/modules/store/middlewares/index.js", 1, 1, "unreferenced-file", "message")
		explainUnresolvedImports(rootunused.UnusedModulesInput{
			Files: []string{"src/main.js", "src/server/middlewares.js", finding.File()},
			Usages: []model.ModuleUsage{
				{DeclarationUsage: model.DeclarationUsage{Unresolved: []model.UnresolvedImport{{Specifier: specifier}}}}, {}, {},
			},
			PackageReach: reach,
		}, []*rule.Finding{finding})
		if got := finding.String("contextualReason") != ""; got != want {
			t.Errorf("%s: hidden = %v", specifier, got)
		}
	}
}

func TestMorePathsThatNameAFile(t *testing.T) {
	for name, example := range map[string]struct{ target, by, text string }{
		"folder of the tests":      {"test/fakes/fake-texts.js", "jest.config.js", "module.exports = { moduleNameMapper: { '^texts$': '<rootDir>/test/fakes/fake-texts' } }"},
		"program without a suffix": {"transfer/adapter.js", "bin/move-orders", "#!/usr/bin/env node\nimport { Adapter } from '../transfer/adapter'\n"},
		"required by a program":    {"transfer/adapter.js", "bin/move-orders", "const { Adapter } = require('../transfer/adapter')\n"},
		"bundler alias":            {"src/panel/stub.jsx", "rollup.config.js", "alias({ find: 'panel/full', replacement: 'panel/stub' })"},
		"index in the path":        {"src/modules/orders/head/index.js", "src/bar.js", "import Head from 'modules/orders/head/index'"},
	} {
		if reason := explained(example.target, map[string]string{example.by: example.text}); !strings.HasPrefix(reason, example.by+":") {
			t.Errorf("%s: reason = %q", name, reason)
		}
	}
	if reason := explained("transfer/adapter.js", map[string]string{"notes/move-orders": "import { Adapter } from '../transfer/adapter'"}); reason != "" {
		t.Errorf("a text outside the program folders: %q", reason)
	}
}

func TestFoldersReadByImports(t *testing.T) {
	const text = "export default (offset) => offset"
	usages := func(files ...string) []model.ModuleUsage {
		var usage model.ModuleUsage
		for _, file := range files {
			usage.Imports = append(usage.Imports, model.ModuleImport{To: file})
		}
		return []model.ModuleUsage{usage}
	}
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/lib/paging.js": text, "/repo/lib/config.js": text, "/repo/lib/index.js": text, "/repo/types/lot.js": "import Base from './base'\nexport default Base",
	}, true)
	for name, example := range map[string]struct {
		file, reason string
		inventory    []string
		usages       []model.ModuleUsage
		more         []string
	}{
		"others imported":  {"lib/paging.js", "", []string{"lib/paging.js", "lib/a.js", "lib/b.js", "lib/c.js"}, usages("lib/a.js", "lib/b.js", "lib/c.js", "lib/a.js"), nil},
		"one imported":     {"lib/paging.js", unnamedExportReason, []string{"lib/paging.js", "lib/a.js", "lib/b.js", "lib/c.js"}, usages("lib/a.js"), nil},
		"others are data":  {"lib/paging.js", unnamedExportReason, []string{"lib/paging.js", "lib/a.js", "lib/b.js", "lib/A.vue", "lib/b.json"}, usages("lib/a.js", "lib/A.vue", "lib/b.json"), nil},
		"only data":        {"lib/paging.js", unnamedExportReason, []string{"lib/paging.js", "lib/a.js", "lib/A.vue", "lib/b.json", "lib/c.json"}, usages("lib/A.vue", "lib/b.json", "lib/c.json"), nil},
		"name of a host":   {"lib/config.js", unnamedExportReason, []string{"lib/config.js", "lib/a.js", "lib/b.js", "lib/c.js"}, usages("lib/a.js", "lib/b.js", "lib/c.js"), nil},
		"index":            {"lib/index.js", unnamedExportReason, []string{"lib/index.js", "lib/a.js", "lib/b.js", "lib/c.js"}, usages("lib/a.js", "lib/b.js", "lib/c.js"), nil},
		"renamed default":  {"types/lot.js", "", []string{"types/lot.js", "types/base.js"}, usages("types/base.js"), nil},
		"several of these": {"types/lot.js", unusedFolderReason, []string{"types/lot.js", "types/a.js", "types/b.js", "types/base.js"}, usages("types/base.js"), []string{"types/a.js", "types/b.js"}},
	} {
		findings := []*rule.Finding{rule.NewFinding(example.file, 1, 1, "unreferenced-file", "message")}
		for _, file := range example.more {
			findings = append(findings, rule.NewFinding(file, 1, 1, "unreferenced-file", "message"))
		}
		explainUnusedFiles(scannedProject{root: "/repo", fileSystem: fileSystem}, example.inventory, example.usages, findings)
		if got := findings[0].String("contextualReason"); got != example.reason {
			t.Errorf("%s: reason = %q", name, got)
		}
	}
}
