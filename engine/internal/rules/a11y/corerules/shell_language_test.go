package corerules

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type languageCase struct {
	name, path, page string
	files            map[string]string
	contextual       bool
}

func checkLanguageCases(t *testing.T, cases []languageCase) {
	t.Helper()
	for _, sample := range cases {
		t.Run(sample.name, func(t *testing.T) {
			const root = "/work/"
			files := map[string]string{root + sample.path: sample.page}
			for name, text := range sample.files {
				files[root+name] = text
			}
			document := template.TemplateDocument(root+sample.path, sample.page, template.DialectHTML, nil)
			var reasons []string
			for _, finding := range CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
				if finding.RuleID() == "a11y-html-missing-lang" {
					reasons = append(reasons, finding.String("contextualReason"))
				}
			}
			if len(reasons) != 1 || (reasons[0] != "") != sample.contextual {
				t.Errorf("got reasons %q, want one finding with contextual=%v", reasons, sample.contextual)
			}
		})
	}
}

func withFile(files map[string]string, name, text string) map[string]string {
	changed := map[string]string{name: text}
	for other, content := range files {
		if other != name {
			changed[other] = content
		}
	}
	return changed
}

func TestRenderedShellLanguage(t *testing.T) {
	const page = `<html><head><link rel="stylesheet" href="/src/a.css"></head><body><div id="root"></div><script type="module" src="/src/main.tsx"></script></body></html>`
	files := map[string]string{
		"package.json":          `{}`,
		"src/main.tsx":          `hydrateRoot(document, <Client />)`,
		"src/server.tsx":        `export const render = () => renderRouterToStream({})`,
		"src/routes/__root.tsx": `export const Root = () => <html lang="en"><body /></html>`,
	}
	checkLanguageCases(t, []languageCase{
		{"rendered document", "index.html", page, files, true},
		{"root without language", "index.html", page, withFile(files, "src/routes/__root.tsx", `export const Root = () => <html><body /></html>`), false},
		{"no server render", "index.html", page, withFile(files, "src/server.tsx", ``), false},
		{"client mounts in the page", "index.html", page, withFile(files, "src/main.tsx", `createRoot(node).render(<App />)`), false},
		{"another page", "public/index.html", page, files, false},
		{"page with text", "index.html", strings.Replace(page, `<div id="root"></div>`, `<div id="root"></div><p>Sorry, we are closed.</p>`, 1), files, false},
	})
}

func TestElectronWindowLanguage(t *testing.T) {
	const page = `<html><head><title>Ledger</title></head><body><h1>Ledger</h1></body></html>`
	const manifest = `{"devDependencies": {"electron": "1"}}`
	const opens = `const win = new BrowserWindow({show: false, webPreferences: {preload: path.join(__dirname, "preload.js")}});
win.once("ready-to-show", win.show); win.loadFile(path.join(__dirname, "../www/ledger.html"));`
	const preload = `window.addEventListener("DOMContentLoaded", () => { document.documentElement.lang = locale; });`
	shown := map[string]string{"package.json": manifest, "src/main.ts": opens, "src/preload.ts": preload}
	const offscreen = `const win = new BrowserWindow({show: false, webPreferences: {offscreen: true}});
const drawing = path.join(__dirname, "www", "ledger.html"); win.loadFile(drawing);`
	const printed = `const view = new WebContentsView({}); view.webContents.loadFile(join(__dirname, "../www/ledger.html"));
view.setBounds({x: 0, y: 0, width: 0, height: 0}); view.webContents.printToPDF({});`
	printing := map[string]string{"package.json": manifest, "src/main.ts": printed}
	checkLanguageCases(t, []languageCase{
		{"preload sets it", "www/ledger.html", page, shown, true},
		{"preload only reads it", "www/ledger.html", page, withFile(shown, "src/preload.ts", `log(document.documentElement.lang)`), false},
		{"preload writes on demand", "www/ledger.html", page, withFile(shown, "src/preload.ts", `const set = v => { document.documentElement.lang = v }`), false},
		{"window without preload", "www/ledger.html", page, withFile(shown, "src/other.ts", `const two = new BrowserWindow({}); two.loadFile("../www/ledger.html")`), false},
		{"window of unknown making", "www/ledger.html", page, withFile(shown, "src/other.ts", `open.loadFile("../www/ledger.html")`), false},
		{"another page", "www/about.html", page, shown, false},
		{"offscreen", "www/ledger.html", page, map[string]string{"package.json": manifest, "main.js": offscreen}, true},
		{"printed out of sight", "www/ledger.html", page, printing, true},
		{"printed view with a size", "www/ledger.html", page, withFile(printing, "src/main.ts", strings.Replace(printed, "height: 0", "height: 80", 1)), false},
		{"hidden until ready", "www/ledger.html", page, map[string]string{"package.json": manifest, "src/main.ts": opens}, false},
		{"Electron started by name", "www/ledger.html", page, withFile(printing, "package.json", `{"scripts": {"start": "electron ."}}`), true},
		{"not an Electron package", "www/ledger.html", page, withFile(printing, "package.json", `{}`), false},
	})
}
