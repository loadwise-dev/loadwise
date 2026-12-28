package coreautofocus_test

import (
	"strings"
	"testing"
)

const helperPage = `import { openVideoOf } from './links';
function openPageOf(event) {
  const target = event.target;
  if (!(target instanceof Element)) return false;
  const link = target.closest('a[href]');
  if (!link) return false;
  open(link.href);
  return true;
}
function Text({ html }) {
  return <div className="text" onClick={(event) => {
    if (openVideoOf(event) || openPageOf(event)) {
      event.preventDefault();
      closeMenu();
      return;
    }
    const link = event.target.closest('a[href]');
    if (link && isLocal(link.href)) { openFile(link.href); return; }
    const address = link?.getAttribute('href') ?? '';
    if (address && isExternal(address)) follow(address);
  }}><Body html={html} /></div>
}`

const videoHelper = `export function openVideoOf(event: { target: EventTarget | null }): boolean {
  const link = (event.target as Element).closest('a[href^="video:"]');
  if (!link) return false;
  play(link.getAttribute('href'));
  return true;
}`

func TestHandlerThatLeavesTheLookupToHelpers(t *testing.T) {
	assertImportedContext(t, helperPage, map[string]string{"/app/links.ts": videoHelper}, true)
	for from, to := range map[string]string{
		"if (!link) return false;\n  play":  "if (!link) toggle();\n  play",
		"if (!link) return false;\n  play(": "if (!link) return true;\n  play(",
		"export function openVideoOf":       "export async function openVideoOf",
		`a[href^="video:"]`:                 `figure`,
	} {
		changed := strings.Replace(videoHelper, from, to, 1)
		if changed == videoHelper {
			t.Fatalf("%q is not in the helper", from)
		}
		assertImportedContext(t, helperPage, map[string]string{"/app/links.ts": changed}, false)
	}
	for from, to := range map[string]string{
		"'./links'":                           "'@/links'",
		"if (address && isExternal(address))": "if (address === '')",
		"if (address && isExternal(":          "if (address.length === 0 || isExternal(",
		"if (link && isLocal(link.href))":     "if (wide && isLocal(link.href))",
		"openPageOf(event)) {":                "openPageOf(event) || openMenu()) {",
		"  open(link.href);\n  return true;":  "  open(link.href);\n  return true;\n}\nfunction openPageOf() {",
	} {
		changed := strings.Replace(helperPage, from, to, 1)
		if changed == helperPage {
			t.Fatalf("%q is not in the page", from)
		}
		assertImportedContext(t, changed, map[string]string{"/app/links.ts": videoHelper}, false)
	}
}

func TestHandlerThatAnotherFunctionMakes(t *testing.T) {
	const source = `function linkHandler(openItem, platform) {
  return (event) => {
    const target = event.target;
    if (!target) return;
    const link = target.closest('a[href][data-id]');
    if (link && link.dataset.id) {
      event.preventDefault();
      return openItem(link.dataset.id, platform);
    }
  };
}
function Grid({ openItem, platform }) {
  const onGridClick = linkHandler(openItem, platform);
  return <div onClick={onGridClick}><Tiles /></div>
}`
	variants(t, source, map[string]string{
		"a[href][data-id]":                 "li[data-id]",
		"return openItem(link.dataset.id,": "} openItem(null,",
		"    if (!target) return;":         "    if (!target) return openMenu();",
		"  return (event) => {":            "  if (platform) return openMenu;\n  return (event) => {",
		"const onGridClick =":              "let onGridClick =",
	}, jsxPage)
	variants(t, strings.Replace(strings.Replace(source, "  const onGridClick = linkHandler(openItem, platform);\n", "", 1), "{onGridClick}", "{linkHandler(openItem, platform)}", 1),
		map[string]string{"a[href][data-id]": "li[data-id]"}, jsxPage)
}
