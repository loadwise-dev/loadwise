package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestElementTemplatesTakeTheirParentsProps(t *testing.T) {
	const alt, frame = "a11y-img-missing-alt", "a11y-iframe-missing-title"
	for _, example := range []struct {
		source, rule string
		contextual   bool
	}{
		{`const Face = (props) => <Picture render={<img src={props.src} />} {...props} />`, alt, true},
		{`const Face = () => <Picture render={<img src={photo} />} alt="Team" />`, alt, true},
		{`const Face = () => <Picture render={<img src={photo} />} size={4} />`, alt, false},
		{`const Face = (props) => <Picture {...props}><img src={photo} /></Picture>`, alt, false},
		{`const Face = (props) => <Picture icon={<img src={photo} />} {...props} />`, alt, false},
		{`const Face = (props) => <Picture render={fallback} {...props}><img src={photo} /></Picture>`, alt, false},
		{`const View = (props) => <Player render={<iframe src={props.src} />} {...props} />`, frame, true},
		{`const View = () => <Player render={<iframe src={clip} />} />`, frame, false},
	} {
		expectContext(t, map[string]string{"/p/src/face.tsx": example.source}, "/p/src/face.tsx", example.rule, example.contextual)
	}
}

func TestImagesInsideAssetContainersAreNotContent(t *testing.T) {
	for source, contextual := range map[string]bool{
		`<x-scene><x-assets><img src="floor.png"></x-assets></x-scene>`: true,
		`<game-preloader><img src="floor.png"></game-preloader>`:        true,
		`<x-scene><img src="floor.png"></x-scene>`:                      false,
		`<asset-card><img src="floor.png"></asset-card>`:                false,
		`<div class="assets"><img src="floor.png"></div>`:               false,
	} {
		expectContext(t, map[string]string{"/p/scene.html": source}, "/p/scene.html", "a11y-img-missing-alt", contextual)
	}
}

func TestMarkupRenderedToAnImage(t *testing.T) {
	const card = `export const Card = () => <div><img src={logo} /></div>`
	const cover = `<html lang="en"><body><img src="logo.png"></body></html>`
	for _, example := range []struct {
		page, source, companion, script string
		contextual                      bool
	}{
		{"/p/og/card.tsx", card, "/p/og/route.ts", `import satori from 'satori'; import { Card } from './card';`, true},
		{"/p/og/card.tsx", card, "/p/og/route.ts", `import satori from 'satori'; import { Other } from './other';`, false},
		{"/p/og/card.tsx", card, "/p/og/route.ts", `import { Card } from './card'; render(Card);`, false},
		{"/p/app/Logo.tsx", card, "/p/app/opengraph-image.tsx", `import { ImageResponse } from 'next/og'; import { Card } from './Logo';`, false},
		{"/p/site/index.html", cover, "/p/site/shoot.js", `await page.goto('file://index.html'); await page.screenshot({ path });`, false},
		{"/p/og/card.tsx", card, "/p/route.ts", `import satori from 'satori'; import { Card } from './card';`, false},
		{"/p/art/cover.html", cover, "/p/art/export.sh", `chrome --headless --screenshot=cover.png cover.html`, true},
		{"/p/art/cover.html", cover, "/p/art/export.sh", `chrome --headless --screenshot=menu.png menu.html`, false},
		{"/p/art/cover.html", cover, "/p/art/draw.mjs", `await page.goto(join(here, 'cover.html')); await page.screenshot({ path });`, true},
		{"/p/art/cover.html", cover, "/p/art/draw.mjs", `http.createServer(() => read('cover.html')).listen(80); await other.screenshot({ path });`, false},
		{"/p/art/cover.html", cover, "/p/art/notes.txt", `chrome --headless --screenshot=cover.png cover.html`, false},
	} {
		files := map[string]string{example.page: example.source, example.companion: example.script}
		expectContext(t, files, example.page, "a11y-img-missing-alt", example.contextual)
	}
	document := template.TemplateDocument("/p/art/cover.html", cover, template.DialectHTML, nil)
	if shown, hidden := verdictCounts(nil, document, "a11y-img-missing-alt"); shown != 1 || hidden != 0 {
		t.Errorf("without a file system: %d shown, %d hidden", shown, hidden)
	}
	corerules.CheckMarkupInFileSystem(nil, template.TemplateDocument("", "", template.DialectHTML, nil))
}

func TestFieldsNobodyFillsIn(t *testing.T) {
	for source, contextual := range map[string]bool{
		`<input type="text" name="honeypot" tabindex="-1">`:                                 true,
		`<input type="text" class="fake-login" tabindex="-1">`:                              true,
		`<input type="text" name="honeypot">`:                                               false,
		`<input type="text" name="nickname" tabindex="-1">`:                                 false,
		`<input type="text" readonly tabindex="-1" style="position:absolute;left:-9999px">`: true,
		`<input type="text" tabindex="-1" style="position:absolute;left:-9999px">`:          false,
		`<input type="text" readonly style="position:absolute;left:-9999px">`:               false,
		`<input type="text" readonly tabindex="-1" style="position:absolute;left:12px">`:    false,
	} {
		expectContext(t, map[string]string{"/p/form.html": source}, "/p/form.html", "a11y-missing-form-label", contextual)
	}
}

func TestLanguageSetByThePagesOwnScript(t *testing.T) {
	const page = `<html><body><h1>Hello</h1><script src="js/main.js?v=2"></script></body></html>`
	for _, example := range []struct {
		page, script, code string
		contextual         bool
	}{
		{page, "/p/js/main.js", `document.documentElement.lang = chosen;`, true},
		{page, "/p/js/main.js", `if (document.documentElement.lang === "en") start();`, false},
		{page, "/p/js/other.js", `document.documentElement.lang = chosen;`, false},
		{`<html><body><h1>Hello</h1><script src="https://cdn.example/js/main.js"></script></body></html>`, "/p/js/main.js", `document.documentElement.lang = chosen;`, false},
	} {
		files := map[string]string{"/p/index.html": example.page, example.script: example.code}
		expectContext(t, files, "/p/index.html", "a11y-html-missing-lang", example.contextual)
	}
}

func TestBackgroundWindowsShowNothing(t *testing.T) {
	for source, contextual := range map[string]bool{
		"<!doctype html>\n<!-- Hidden window that syncs data -->\n<html><body><p>Sync</p></body></html>": true,
		"<!doctype html>\n<!-- Main window of the app -->\n<html><body><p>Sync</p></body></html>":        false,
		"<!doctype html>\n<html><body><!-- Hidden window that syncs data --><p>Sync</p></body></html>":   false,
	} {
		expectContext(t, map[string]string{"/p/sync.html": source}, "/p/sync.html", "a11y-html-missing-lang", contextual)
	}
}

func TestMockProfileInAWorkspacePackage(t *testing.T) {
	const form = `const Entry = () => { const [entry, setEntry] = useState<Person>(randomMock); return <input type="email" value={entry.email} onChange={write} />; };`
	for sourcePath, contextual := range map[string]bool{
		"/p/apps/testbed/src/Entry.tsx": true,
		"/p/apps/website/src/Entry.tsx": false,
	} {
		parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: sourcePath, Path: tspath.Path(sourcePath)}, form, core.ScriptKindTSX)
		// The scan of a workspace package names files from that package.
		document := a11ycore.JSXDocument(parsed, "src/Entry.tsx")
		shown, hidden := verdictCounts(nil, document, "a11y-input-missing-autocomplete")
		if shown+hidden != 1 || (hidden == 1) != contextual {
			t.Errorf("%s: %d shown, %d hidden, want contextual %v", sourcePath, shown, hidden, contextual)
		}
	}
}

func TestNoscriptTextIsNotPageContent(t *testing.T) {
	const script = `document.documentElement.lang = locale;`
	for page, contextual := range map[string]bool{
		`<html><head><title>App</title></head><body><noscript>Turn on scripts.</noscript><div id="app"></div></body></html>`: true,
		`<html><head><title>App</title></head><body><p>Turn on scripts.</p><div id="app"></div></body></html>`:               false,
	} {
		files := map[string]string{"/p/index.html": page, "/p/package.json": "{}", "/p/src/locale.ts": script}
		expectContext(t, files, "/p/index.html", "a11y-html-missing-lang", contextual)
	}
}

func TestDemonstrationsAreContextForPageRulesOnly(t *testing.T) {
	const image = `const View = () => <img src={photo} />`
	expectContext(t, map[string]string{"/p/src/card.stories.tsx": image}, "/p/src/card.stories.tsx", "a11y-img-missing-alt", true)
	expectContext(t, map[string]string{"/p/src/card.tsx": image}, "/p/src/card.tsx", "a11y-img-missing-alt", false)
	const button = `const View = () => <form><button onClick={open}>Open</button></form>`
	expectContext(t, map[string]string{"/p/src/card.stories.tsx": button}, "/p/src/card.stories.tsx", "a11y-button-missing-type", false)
}
