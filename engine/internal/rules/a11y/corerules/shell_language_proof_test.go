package corerules

import (
	"strings"
	"testing"
)

// The proofs below look complete at first sight, but the page can still reach a person without a language.
func TestRenderedShellNeedsTheWholeProof(t *testing.T) {
	const page = `<html><body><div id="root"></div><script type="module" src="/src/main.tsx"></script></body></html>`
	const root = `export const Root = () => <html lang="en"><body /></html>`
	files := map[string]string{
		"package.json":          `{}`,
		"src/main.tsx":          `hydrateRoot(document, <Client />)`,
		"src/server.tsx":        `export const render = () => renderRouterToStream({})`,
		"src/routes/__root.tsx": root,
	}
	checkLanguageCases(t, []languageCase{
		{"language from the locale", "index.html", page, withFile(files, "src/routes/__root.tsx", `const Root = () => <html className="x" lang={locale}><body /></html>`), true},
		{"error page without language", "index.html", page, withFile(files, "src/routes/__root.tsx", root+"\n"+`const Failed = () => <html><body>Sorry</body></html>`), false},
		{"language of no value", "index.html", page, withFile(files, "src/routes/__root.tsx", `const Root = () => <html lang={undefined}><body /></html>`), false},
		{"only mails rendered on the server", "index.html", page, withFile(files, "src/server.tsx", `send(renderToString(<Welcome />))`), false},
		{"server render commented out", "index.html", page, withFile(files, "src/server.tsx", `// renderRouterToStream({})`), false},
		{"page shipped in a phone application", "index.html", page, withFile(files, "package.json", `{"dependencies": {"@capacitor/core": "7"}}`), false},
	})
}

// A script that dumps a page is often a smoke test of the page that people open.
func TestPageDumpedByASmokeTestStaysVisible(t *testing.T) {
	const page = `<html><head><title>Shop</title></head><body><div id="root"></div><script src="shop.js"></script></body></html>`
	checkLanguageCases(t, []languageCase{{"smoke test", "index.html", page, map[string]string{
		"package.json": `{}`, "smoke.mjs": `if (run(chrome, ['--dump-dom', 'index.html']).includes('<div id="root"></div>')) fail()`}, false}})
}

const ledgerPage = `<html><head><title>Ledger</title></head><body><h1>Ledger</h1></body></html>`
const electronManifest = `{"devDependencies": {"electron": "1"}}`

func TestPreloadLanguageNeedsEveryWindow(t *testing.T) {
	const withPreload = `new BrowserWindow({webPreferences: {preload: path.join(__dirname, "preload.js")}})`
	const load = `win.loadFile(path.join(__dirname, "../www/ledger.html"));`
	const writes = `window.addEventListener("DOMContentLoaded", () => { document.documentElement.lang = locale; });`
	files := map[string]string{"package.json": electronManifest, "src/main.ts": `const win = ` + withPreload + `; ` + load, "src/preload.ts": writes}
	main := func(source string) map[string]string { return withFile(files, "src/main.ts", source) }
	preload := func(source string) map[string]string { return withFile(files, "src/preload.ts", source) }
	other := func(source string) map[string]string { return withFile(files, "src/other.ts", source) }
	var cases []languageCase
	add := func(name string, files map[string]string, contextual bool) {
		cases = append(cases, languageCase{name, "www/ledger.html", ledgerPage, files, contextual})
	}
	add("window made in one place", files, true)
	add("window kept in a variable of the script", main(`let win = null; function open() { win = `+withPreload+`; `+load+` win.on("closed", () => { win = null; }); }`), true)
	add("window kept in a field", main(`class Shell { open() { this.win = `+withPreload+`; this.win.loadFile(path.join(__dirname, "../www/ledger.html")); } }`), true)
	add("development server and built file", main(`const win = `+withPreload+"; if (dev) win.loadURL(`${address}/ledger.html`); else "+load), true)
	add("same name in another function", main(`function open() { const win = `+withPreload+`; `+load+` } function about() { const win = new BrowserWindow({}); win.loadFile("about.html"); }`), true)
	add("build configuration names the page", withFile(files, "build.config.ts", `export default {input: "www/ledger.html"}`), true)
	add("second opener sets the language itself", other(`frame.src = "www/ledger.html"; frame.onload = () => { frame.contentDocument.documentElement.lang = locale; };`), true)

	add("list of file types", other(`const readable = [".html", ".md"];`), true)
	add("caller adds the ending", other("const show = name => new BrowserWindow({}).loadFile(name); show(`${topic}.html`);"), false)

	add("window given as a parameter", main(`const win = `+withPreload+`; function open(win) { `+load+` }`), false)
	add("window made in another function", main(`function first() { const win = `+withPreload+`; } function open() { `+load+` }`), false)
	add("one of two makings has no preload", main(`let win = new BrowserWindow({}); if (translated) win = `+withPreload+`; `+load), false)
	add("later options win", main(`const win = new BrowserWindow({webPreferences: {preload: path.join(__dirname, "preload.js"), ...extra}}); `+load), false)
	add("options changed after they are written", main(`const options = {webPreferences: {preload: path.join(__dirname, "preload.js")}}; options.webPreferences = {}; const win = new BrowserWindow(options); `+load), false)
	add("page name handed to a helper", other(`function show(name) { const box = new BrowserWindow({}); box.loadFile(path.join(__dirname, name)); } show("ledger.html");`), false)
	add("helper adds the ending", other("function show(name) { const box = new BrowserWindow({}); box.loadFile(`www/${name}.html`); } show(\"ledger\");"), false)
	add("helper joins the ending", other(`function show(name) { const box = new BrowserWindow({}); box.loadFile("www/" + name + ".html"); } show("ledger");`), false)
	add("page chosen by a condition", other(`const box = new BrowserWindow({}); box.loadFile(first ? "welcome.html" : "ledger.html");`), false)
	add("browser build opens the page", other(`frame.src = "www/ledger.html";`), false)
	add("script that only checks the web part", withFile(files, "package.json", `{"scripts": {"typecheck:web": "tsc"}, "devDependencies": {"electron": "1"}}`), true)
	add("script that makes a web site", withFile(files, "package.json", `{"scripts": {"build:web": "vite build"}, "devDependencies": {"electron": "1"}}`), false)

	add("preload may stop first", preload(`window.addEventListener("DOMContentLoaded", () => { if (!locale) return; document.documentElement.lang = locale; });`), false)
	add("preload writes nothing", preload(`window.addEventListener("DOMContentLoaded", () => { document.documentElement.lang = undefined; });`), false)
	add("preload sets an empty attribute", preload(`window.addEventListener("DOMContentLoaded", () => { document.documentElement.setAttribute("lang", ""); });`), false)
	add("preload writes before the page exists", preload(`document.documentElement.lang = locale;`), false)
	add("preload waits for an image", preload(`logo.addEventListener("load", () => { document.documentElement.lang = locale; });`), false)
	add("preload write in a comment", preload(`window.addEventListener("DOMContentLoaded", () => { /* document.documentElement.lang = locale; */ });`), false)
	checkLanguageCases(t, cases)
}

func TestWindowOutOfSightNeedsProof(t *testing.T) {
	const hidden = `async function print() { const win = new BrowserWindow({show: false}); await win.loadFile("www/ledger.html"); await win.webContents.printToPDF({}); win.close(); }`
	const view = `function print(host) { const view = new WebContentsView({}); host.contentView.addChildView(view); view.webContents.loadFile("www/ledger.html");
view.setBounds({x: 0, y: 0, width: 0, height: 0}); view.webContents.printToPDF({}); host.contentView.removeChildView(view); }`
	var cases []languageCase
	add := func(name, source string, contextual bool) {
		cases = append(cases, languageCase{name, "www/ledger.html", ledgerPage, map[string]string{"package.json": electronManifest, "main.js": source}, contextual})
	}
	before := func(statement string) string { return strings.Replace(hidden, "win.close();", statement, 1) }
	add("hidden window that prints", hidden, true)
	add("empty view that prints", view, true)
	add("shown when ready", before(`win.once("ready-to-show", () => win.show());`), false)
	add("restored later", before(`win.restore();`), false)
	add("handed to a function that shows it", before(`showWhenReady(win);`), false)
	add("kept in a list", before(`windows.push(win);`), false)
	add("returned in an object", before(`return {win};`), false)
	add("shown by a computed name", before(`win["show"]();`), false)
	add("window other scripts can reach", `export const win = new BrowserWindow({show: false}); win.loadFile("www/ledger.html"); win.webContents.print();`, false)
	add("window exported by name", `const win = new BrowserWindow({show: false}); win.loadFile("www/ledger.html"); win.webContents.print(); export { win };`, false)
	add("window in a field", `class Printer { print() { this.win = new BrowserWindow({show: false}); this.win.loadFile("www/ledger.html"); this.win.webContents.print(); } }`, false)
	add("hidden without a reason", strings.Replace(hidden, "await win.webContents.printToPDF({});", "", 1), false)
	add("offscreen turned off by a condition", `const win = new BrowserWindow({webPreferences: {offscreen: headless}}); win.loadFile("www/ledger.html");`, false)
	add("offscreen overridden", `const win = new BrowserWindow({webPreferences: {offscreen: true, ...extra}}); win.loadFile("www/ledger.html");`, false)
	add("also opened on screen", hidden+` function open() { const shown = new BrowserWindow({}); shown.loadFile("www/ledger.html"); }`, false)
	checkLanguageCases(t, cases)
}

// Every form of name must be read without stopping the scan.
func TestWindowScriptReadsUnusualCode(t *testing.T) {
	readWindowScript("/work/main.ts", `
const [, second = 1, ...rest] = pair; const {a: {b}, ["c" + 1]: d, ...others} = object; let later; let typed: string;
function swap([, right], {left}, this_, ...more) { try { later = right } catch { return } }
function typed(this: Window, value?: string) { return }
for (const item of list) {} for (const key in object) {} for (;;) { break } for (item of list) {}
class Shell { static #hidden = 1; "quoted" = 2; [computed] = 3; empty; get win() { return super.win } constructor(private readonly host) { super() } }
[first, second] = [second, first]; ({left: later} = object); later ||= 1; object.left.right = 1; object["left"] = 1; (() => {})(); later?.();
import("x"); new Window; new Window(); label: while (true) { break label } enum Kind { One } type Page = {name: string; [key: string]: string};
declare module "x" { export function open(name: string): void } export default function () {} export * from "y"; import z, {q as w} from "z";
win.loadFile(); win.loadFile(...pages); win.loadFile(name = "a.html"); win?.webContents?.loadURL?.(`+"`${a}.html`"+`); path.join(...parts, "a.html"); win.setBounds();
new BrowserWindow({...options, show() {}, get x() { return 1 }, ["y"]: 1, 5: 1, webPreferences}); (win as any).loadFile("a.html"); win!.loadFile("a.html");
`)
	writesLanguageOnLoad(parseScript("/work/preload.ts", `addEventListener(); addEventListener("load"); addEventListener("load", listen); addEventListener("load", () => run());
window.addEventListener("load", ...listeners); run(); value = 1; "use strict"; document.documentElement.setAttribute(); if (a) { throw 1 }`).Statements.Nodes)
}
