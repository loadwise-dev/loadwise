package corerules_test

import (
	"strings"
	"testing"
)

func TestNameWrittenFromAMessageKeyAttribute(t *testing.T) {
	const button = "a11y-button-missing-name"
	const page, script, manifest = "/p/src/popup.html", "/p/src/js/page.js", "/p/package.json"
	example := func(name, markup, code string, contextual bool) projectExample {
		return projectExample{name, page, button, map[string]string{page: markup, script: code, manifest: "{}"}, contextual}
	}
	const textLoop = `document.querySelectorAll("[data-message-id]").forEach(el => {
  el.textContent = browser.i18n.getMessage(el.dataset.messageId);
});`
	const labelLoop = `document.querySelectorAll('[i18n-aria-label]').forEach((element) => {
  element.setAttribute('aria-label', i18next.t(element.getAttribute('i18n-aria-label')))
})`
	const messageButton = `<div><button id="deny" data-message-id="openInContainer"></button></div>`
	const labelButton = `<div><button id="close" i18n-aria-label="close.label"><img src="x.png" alt=""></button></div>`
	checkProjects(t, []projectExample{
		example("script writes the message as text", messageButton, textLoop, true),
		example("script writes the message as aria-label", labelButton, labelLoop, true),
		example("no script reads the attribute", messageButton, `save()`, false),
		example("script reads another attribute", labelButton, strings.ReplaceAll(labelLoop, "i18n-aria-label", "i18n-title"), false),
		example("script reads it without writing a name", messageButton, `document.querySelectorAll("[data-message-id]").forEach(el => log(browser.i18n.getMessage(el.dataset.messageId)));`, false),
		example("a bare i18n attribute that targets a tooltip", `<div><button i18n="title:save"></button></div>`, strings.ReplaceAll(textLoop, "data-message-id", "i18n"), false),
		example("an empty key", `<div><button data-message-id=""></button></div>`, textLoop, false),
		example("an empty button without a key", `<div><button id="deny"></button></div>`, textLoop, false),
		example("for-of loop writes the message as text", messageButton, `for (const el of document.querySelectorAll("[data-message-id]")) {
  el.textContent = browser.i18n.getMessage(el.dataset.messageId);
}`, true),
		example("script writes the message into another element", messageButton, `document.querySelectorAll('[data-message-id]').forEach((el) => {
  el.addEventListener('click', () => { toast.textContent = browser.i18n.getMessage(el.dataset.messageId) })
})`, false),
		example("selector beside an unrelated text write", messageButton, `const prompts = document.querySelectorAll('[data-message-id]');
heading.textContent = browser.i18n.getMessage('title');`, false),
	})
}

func TestComponentLibraryMenuItemIsInteractive(t *testing.T) {
	const clickable = "a11y-clickable-non-interactive"
	const page, manifest = "/p/src/app/helper.component.html", "/p/package.json"
	const menu = `<clr-dropdown><button clrDropdownTrigger>Help</button><clr-dropdown-menu><div clrDropdownItem (click)="showDocs()">Docs</div></clr-dropdown-menu></clr-dropdown>`
	example := func(name, markup, dependencies string, contextual bool) projectExample {
		return projectExample{name, page, clickable, map[string]string{page: markup, manifest: `{"dependencies": {` + dependencies + `}}`}, contextual}
	}
	checkProjects(t, []projectExample{
		example("dropdown item of the library", menu, `"@clr/angular": "^12.0.2"`, true),
		{"dropdown item deep below its package", "/p/src/app/modules/shared/components/smart/helper/helper.component.html", clickable,
			map[string]string{"/p/src/app/modules/shared/components/smart/helper/helper.component.html": menu, manifest: `{"dependencies": {"@clr/angular": "^12.0.2"}}`}, true},
		example("library not installed", menu, `"@angular/core": "^12.0.0"`, false),
		example("plain clickable element", strings.Replace(menu, " clrDropdownItem", "", 1), `"@clr/angular": "^12.0.2"`, false),
	})
}
