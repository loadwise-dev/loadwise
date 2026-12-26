package corerules_test

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestEverydayAttributeProvesNoTranslator(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/app/package.json": `{}`,
		"/app/src/x.js":     `document.querySelectorAll('[data-id]').forEach(el => el.textContent = labels[el.dataset.id])`,
	}, true)
	document := template.TemplateDocument("/app/page.html", `<button data-id="7"></button>`, template.DialectHTML, nil)
	findings := corerules.CheckMarkupInFileSystem(fileSystem, document)
	if len(findings) != 1 || findings[0].String("contextualReason") != "" {
		t.Errorf("want the button shown, got %v", findings)
	}
}

func TestKeyedAttributeSpeedOnLargeInput(t *testing.T) {
	script := strings.Repeat("{ const found = document.querySelectorAll('[data-xz]'); found.forEach(el => mark(el, t(1))) }\n", 8000)
	fileSystem := vfstest.FromMap(map[string]string{"/app/package.json": `{}`, "/app/src/x.js": script}, true)
	page := strings.Repeat("<button data-xz=\"_tip\"></button>\n", 5000)
	started := time.Now()
	corerules.CheckMarkupInFileSystem(fileSystem, template.TemplateDocument("/app/page.html", page, template.DialectHTML, nil))
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Errorf("took %s", elapsed)
	}
}

func TestButtonNamedByKeyedAttributeLoop(t *testing.T) {
	for _, sample := range []struct {
		name, folder, script string
		explained            bool
	}{
		{"dataset through a variable", "src", `const found = wrap.querySelectorAll('*[data-xz]'); for (const el of found) { el.innerHTML = this.transl(el.dataset.xz!) }`, true},
		{"jQuery each in a js folder", "js", `$('[data-xz]').each(function () { const element = $(this); element.html(translate(element.attr('data-xz'))); });`, true},
		{"build step with a choice by element kind", "build", `const nodes = Array.from(document.querySelectorAll('[data-xz]'));
			nodes.forEach((node) => { const text = options.messages(node.getAttribute('data-xz'));
			if (node.localName === 'meta') { node.setAttribute('content', text) } else { node.innerHTML = text } });`, true},
		{"message table", "src", `document.querySelectorAll('[data-xz]').forEach(el => el.textContent = labels[el.dataset.xz])`, true},
		{"not a message", "src", `document.querySelectorAll('[data-xz]').forEach(el => el.innerHTML = renderIcon(el.dataset.xz))`, false},
		{"another attribute's value", "src", `document.querySelectorAll('[data-xz]').forEach(el => el.textContent = translate(el.dataset.other))`, false},
		{"writes another element", "src", `document.querySelectorAll('[data-xz]').forEach(el => toast.textContent = translate(el.dataset.xz))`, false},
		{"writes a tooltip only", "src", `document.querySelectorAll('[data-xz]').forEach(el => el.title = translate(el.dataset.xz))`, false},
		{"behind a condition", "src", `document.querySelectorAll('[data-xz]').forEach(el => { if (ready) el.textContent = translate(el.dataset.xz) })`, false},
		{"skipped by a return", "src", `document.querySelectorAll('[data-xz]').forEach(el => { if (el.firstChild) return; el.textContent = translate(el.dataset.xz) })`, false},
		{"buttons take another branch", "src", `for (const el of document.querySelectorAll('[data-xz]')) { if (el.tagName === 'BUTTON') { mark(el) } else { el.textContent = translate(el.dataset.xz) } }`, false},
		{"selector of other elements", "src", `document.querySelectorAll('span[data-xz]').forEach(el => el.textContent = translate(el.dataset.xz))`, false},
		{"a picture lookup", "src", `document.querySelectorAll('[data-xz]').forEach(el => el.innerHTML = i18n.getFlag(el.dataset.xz))`, false},
		{"an icon table", "src", `document.querySelectorAll('[data-xz]').forEach(el => el.innerHTML = langIcons[el.dataset.xz])`, false},
		{"owner is a message service", "src", `document.querySelectorAll('[data-xz]').forEach(el => el.textContent = messageService.unread(el.dataset.xz))`, false},
		{"negated tag test", "src", `for (const el of document.querySelectorAll('[data-xz]')) { if (el.tagName !== 'SPAN') { el.title = translate(el.dataset.xz) } else { el.textContent = translate(el.dataset.xz) } }`, false},
		{"buttons in a tag list", "src", `for (const el of document.querySelectorAll('[data-xz]')) { if (ICONS.includes(el.tagName)) { mark(el) } else { el.textContent = translate(el.dataset.xz) } }`, false},
		{"a class of buttons takes the other branch", "src", `for (const el of document.querySelectorAll('[data-xz]')) { if (el.closest('.toolbar')) { mark(el) } else { el.textContent = translate(el.dataset.xz) } }`, false},
		{"holder name reused", "src", `const e = document.querySelectorAll('[data-xz]'); function f(e) { e.forEach(el => el.textContent = translate(el.dataset.xz)) }`, false},
		{"holder reassigned", "src", `let found = document.querySelectorAll('[data-xz]'); found = spans; found.forEach(el => el.textContent = translate(el.dataset.xz))`, false},
		{"a test folder", "src/__tests__", `document.querySelectorAll('[data-xz]').forEach(el => el.textContent = translate(el.dataset.xz))`, false},
		{"a copied library", "src/vendor", `document.querySelectorAll('[data-xz]').forEach(el => el.textContent = translate(el.dataset.xz))`, false},
		{"another package", "src/widget", `document.querySelectorAll('[data-xz]').forEach(el => el.textContent = translate(el.dataset.xz))`, false},
	} {
		fileSystem := vfstest.FromMap(map[string]string{
			"/app/package.json":               `{}`,
			"/app/" + sample.folder + "/x.ts": sample.script,
			"/app/src/widget/package.json":    `{}`,
		}, true)
		document := template.TemplateDocument("/app/page.html", `<button data-xz="_tip"></button>`, template.DialectHTML, nil)
		findings := corerules.CheckMarkupInFileSystem(fileSystem, document)
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != sample.explained {
			t.Errorf("%s: want explained=%v, got %v", sample.name, sample.explained, findings)
		}
	}
}
