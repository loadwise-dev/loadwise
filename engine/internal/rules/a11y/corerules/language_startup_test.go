package corerules_test

import (
	"strconv"
	"strings"
	"testing"
)

func TestLanguageGivenWhilePageStarts(t *testing.T) {
	const page = "/p/index.html"
	const ui5 = `<html><head><title>App</title><script id="sap-ui-bootstrap" src="https://ui5.example/resources/sap-ui-core.js"></script></head><body><div data-name="app"></div></body></html>`
	example := func(name, markup string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, page, langRule, markup, contextual, others...)
	}
	const translated = `<html><head><title data-i18n="title"></title></head><body><button data-i18n="start"></button><script type="module" src="bundles/main.js"></script></body></html>`
	const writer = `document.documentElement.lang = lang;`
	manifest := []string{"/p/package.json", `{}`, "/p/src/main.ts", `import "./locale";`, "/p/src/locale.ts", writer}
	var many strings.Builder
	files := []string{"/p/lang.js", `$("html").attr('lang', code);`}
	for index := range 30 {
		name := "part" + strconv.Itoa(index) + ".js"
		many.WriteString(`<script src="` + name + `"></script>`)
		files = append(files, "/p/"+name, "var part;")
	}
	long := `<html><head><title>App</title>` + many.String() + `<script src="lang.js"></script></head><body><p>Hi</p></body></html>`
	checkProjects(t, []projectExample{
		example("UI5 bootstrap", ui5, true),
		example("UI5 bootstrap in a comment", strings.Replace(ui5, `<script id`, `<!-- <script id`, 1)+"-->", false),
		example("another script", strings.Replace(ui5, "sap-ui-core.js", "core.js", 1), false),
		example("text filled by keys", translated, true, manifest...),
		example("only another page's script writes a language", translated, false,
			"/p/package.json", `{}`, "/p/src/main.ts", "translate(document);", "/p/src/options.ts", writer),
		example("no source has the name of the bundle", translated, false, "/p/package.json", `{}`, "/p/src/options.ts", writer),
		example("same file name in the folder of another page", strings.Replace(translated, "main.js", "index.js", 1), false,
			"/p/package.json", `{}`, "/p/src/popup/index.ts", "translate(document);", "/p/src/options/index.ts", writer),
		example("script with a similar name", strings.Replace(ui5, "sap-ui-core.js", "sap-ui-core-mock.js", 1), false),
		example("words beside the keys", strings.Replace(translated, `></button>`, `>Start</button>`, 1), false, manifest...),
		example("no code writes a language", translated, false, "/p/package.json", `{}`, "/p/src/locale.ts", "export {}"),
		example("writer past the twentieth script", long, true, files...),
		example("no writer among many scripts", long, false, append([]string{"/p/lang.js", "var code;"}, files[2:]...)...),
	})
}

func TestSecondHtmlTagTakesTheFirstOnesLanguage(t *testing.T) {
	count := func(markup string) int {
		return len(projectFindings(inRepository(map[string]string{"/p/404.html": markup}), "/p/404.html", langRule))
	}
	if found := count("<html lang=\"en\">\n<!-- old -->\n<html>\n<head><title>Gone</title></head><body><p>Gone</p></body></html>"); found != 0 {
		t.Errorf("two start tags in a row: %d findings", found)
	}
	if found := count("{% if a %}<html lang=\"en\">{% else %}<html>{% endif %}<head><title>Gone</title></head><body><p>Gone</p></body></html>"); found == 0 {
		t.Error("alternative start tags are not reported")
	}
}

func TestLanguageOfFramedPlaceholder(t *testing.T) {
	const page = "/p/www/article.html"
	const markup = `<html><head><meta charset="utf-8"></head><body></body></html>`
	const frame = `<iframe id="content" src="article.html"></iframe>`
	example := func(name, text string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, page, langRule, text, contextual, others...)
	}
	checkProjects(t, []projectExample{
		example("framed and empty", markup, true, "/p/www/index.html", frame),
		example("with a title", strings.Replace(markup, `</head>`, `<title>Article</title></head>`, 1), false, "/p/www/index.html", frame),
		example("with text", strings.Replace(markup, `<body>`, `<body><p>Hello</p>`, 1), false, "/p/www/index.html", frame),
		example("also linked", markup, false, "/p/www/index.html", frame, "/p/www/menu.html", `<a href="article.html">Read</a>`),
		example("not framed", markup, false),
		example("also opened from another folder", markup, false, "/p/www/index.html", frame, "/p/www/js/app.js", `window.open("article.html");`),
		example("template of a build", markup, false, "/p/www/index.html", frame,
			"/p/webpack.config.js", `new HtmlWebpackPlugin({ template: "www/article.html" });`),
	})
}

func TestViewportOfPageSentToFrame(t *testing.T) {
	const page = "/p/data/bar.html"
	const markup = `<html lang="en"><head><title>Bar</title><meta name="viewport" content="width=device-width, user-scalable=no"></head><body><p>Hi</p></body></html>`
	const sender = `send(tab, "show", { barUrl: browser.getURL("data/bar.html") });`
	const framer = `const iframe = document.createElement("iframe"); iframe.src = data["barUrl"];`
	const listed = `{"manifest_version": 3, "web_accessible_resources": ["data/bar.html"]}`
	const router = `if (path.endsWith("/bar.html")) { render(); }`
	example := func(name string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, page, zoomRule, markup, contextual, others...)
	}
	checkProjects(t, []projectExample{
		example("address sent to a frame", true, "/p/send.js", sender, "/p/frame.js", framer, "/p/manifest.json", listed, "/p/route.js", router),
		example("also named by a test", true, "/p/send.js", sender, "/p/frame.js", framer, "/p/bar.test.js", `expect(list).toContain('data/bar.html');`),
		example("module of the same bare name", true, "/p/send.js", sender, "/p/frame.js", framer, "/p/use.js", `import bar from './services/bar';`),
		example("not an extension address", false, "/p/send.js", `send(tab, { barUrl: "data/bar.html" });`, "/p/frame.js", framer),
		example("property that no frame takes", false, "/p/send.js", sender),
		example("property also opened", false, "/p/send.js", sender, "/p/frame.js", framer, "/p/open.js", `window.open(data.barUrl);`),
		example("property opened by its bare name", false, "/p/send.js", sender, "/p/frame.js", framer, "/p/open.js", `const { barUrl } = data; window.open(barUrl);`),
		example("property passed to a helper", false, "/p/send.js", sender, "/p/frame.js", framer, "/p/open.js", `openTab(data.barUrl);`),
		example("property with a type", true, "/p/send.js", sender, "/p/frame.js", framer, "/p/types.ts", `interface Shown { barUrl: string }`),
		example("only listed", false, "/p/manifest.json", listed),
		example("also opened by name", false, "/p/send.js", sender, "/p/frame.js", framer, "/p/open.js", `window.open("data/bar.html");`),
	})
}

func TestViewportOfDeveloperToolsPanel(t *testing.T) {
	const page = "/p/public/empty.html"
	const markup = `<html lang="en"><head><title>Panel</title><meta name="viewport" content="width=device-width, maximum-scale=1"></head><body></body></html>`
	const panel = `export const create = (name) => browser.devtools.panels.create(name, 'icon.png', 'empty.html');`
	example := func(name string, contextual bool, others ...string) projectExample {
		return repositoryPage(name, page, zoomRule, strings.Replace(markup, "<body></body>", "<body><p>Hi</p></body>", 1), contextual, others...)
	}
	checkProjects(t, []projectExample{
		example("developer tools panel", true, "/p/devtools/utils.ts", panel),
		example("also a tab", false, "/p/devtools/utils.ts", panel, "/p/open.js", `chrome.tabs.create({ url: 'empty.html' });`),
		example("another panel api", false, "/p/devtools/utils.ts", `dock.panels.create(name, 'icon.png', 'empty.html');`),
		example("another page of the same name", false, "/p/devtools/utils.ts", panel, "/p/other/empty.html", ""),
	})
}

func TestLanguageOfPageBuiltFromFolderOfItsName(t *testing.T) {
	const markup = `<html><head><title data-i18n="title"></title><script src="../dist/index.js"></script></head><body><p data-i18n="hello"></p></body></html>`
	files := []string{"/p/package.json", `{}`, "/p/src/popup/index.ts", `document.documentElement.lang = lang;`, "/p/src/options/index.ts", "translate(document);"}
	checkProjects(t, []projectExample{
		repositoryPage("source writes a language", "/p/pages/popup.html", langRule, markup, true, files...),
		repositoryPage("source of the other page does not", "/p/pages/options.html", langRule, markup, false, files...),
	})
}
