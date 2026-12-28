package corerules

import (
	"strings"
	"testing"
)

func TestElectronOptionsChangedBeforeTheWindow(t *testing.T) {
	const page = `<html><head><title>Ledger</title></head><body><h1>Ledger</h1></body></html>`
	const opens = `function create() {
const prefs = {show: false, webPreferences: {preload: path.join(__dirname, "preload.js")}};
prefs.width = 800;
CHANGE
const win = new BrowserWindow(prefs);
win.once("ready-to-show", win.show); win.loadFile(path.join(__dirname, "../www/ledger.html")); }`
	files := func(change string) map[string]string {
		return map[string]string{
			"package.json":   `{"devDependencies": {"electron": "1"}}`,
			"src/main.ts":    strings.Replace(opens, "CHANGE", change, 1),
			"src/preload.ts": `window.addEventListener("DOMContentLoaded", () => { document.documentElement.lang = locale; });`,
		}
	}
	checkLanguageCases(t, []languageCase{
		{"position set afterwards", "www/ledger.html", page, files(""), true},
		{"preferences replaced", "www/ledger.html", page, files(`prefs.webPreferences = {};`), false},
		{"preload replaced", "www/ledger.html", page, files(`prefs.webPreferences.preload = other;`), false},
		{"another object of the name handed over", "www/ledger.html", page, files(`} function store(prefs) { save(prefs); } function other() {
const prefs = {show: false, webPreferences: {preload: path.join(__dirname, "preload.js")}}; prefs.x = 1;`), true},
		{"preferences merged in", "www/ledger.html", page, files(`Object.assign(prefs, custom);`), false},
		{"handed to a function", "www/ledger.html", page, files(`customize(prefs);`), false},
		{"replaced by a computed name", "www/ledger.html", page, files(`prefs["webPreferences"] = {};`), false},
		{"changed through another name", "www/ledger.html", page, files(`const web = prefs.webPreferences; web.preload = other;`), false},
		{"second object", "www/ledger.html", page, files(`if (kiosk) prefs = {webPreferences: {}};`), false},
	})
}
