package corerules_test

import (
	"strings"
	"testing"
)

func TestLabelOfAHiddenFieldWithStylesInTheFile(t *testing.T) {
	const path = "/app/src/Upload.vue"
	upload := func(field, styles string) string {
		return `<template><div class="upload">` + field + `</div></template><style scoped>` + styles + `</style>`
	}
	field := `<input :value="value" hidden type="text" />`
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"styles for other elements", path, upload(field, `.upload { display: flex; img { display: block } }`), true},
		{"a style for inputs", path, upload(field, `.upload input { display: block }`), false},
		{"a universal child style", path, upload(field, `.upload > * { display: block }`), false},
		{"a pseudo-class child style", path, upload(field, `.upload > :not(label) { display: block }`), false},
		{"imported styles", path, upload(field, `@import "shared.css";`), false},
		{"a class the styles may build", path, upload(`<input class="upload__field" hidden type="text" />`, `.upload { &__field { display: block } }`), false},
	})
}

func TestLabelOfACodeMirrorSource(t *testing.T) {
	const path = "/app/src/Code.vue"
	page := func(field, script string) string {
		return `<template><div>` + field + `</div></template><script>` + script + `</script>`
	}
	field := `<textarea ref="source"></textarea>`
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"by component reference", path, page(field, `export default { mounted() { CodeMirror.fromTextArea(this.$refs.source, {}) } }`), true},
		{"by ref value", path, page(field, `const source = ref(null); CodeMirror.fromTextArea(source.value, options)`), true},
		{"another textarea", path, page(field, `CodeMirror.fromTextArea(this.$refs.other, {})`), false},
		{"no editor", path, page(field, `export default {}`), false},
	})
}

func TestTypelessButtonWithACancellingClassMethod(t *testing.T) {
	const template = "/app/src/join.component.html"
	form := `<form (submit)="stay($event)"><button (click)="register()">Send</button></form>`
	component := func(name, body string, contextual bool) projectExample {
		source := "export class Join {\n  stay(event) {\n" + body + "\n  }\n}\n"
		return projectExample{name, template, "a11y-button-missing-type",
			map[string]string{template: form, "/app/src/join.component.ts": source}, contextual}
	}
	checkProjects(t, []projectExample{
		component("the method only cancels", "    event.preventDefault()", true),
		component("the method also saves", "    event.preventDefault()\n    this.save()", false),
		component("the method does not cancel", "    return", false),
	})
}

func TestTypelessButtonWithAnArrowHandlingItsEvent(t *testing.T) {
	const path = "/app/src/Keys.tsx"
	keys := func(handler, body string) string {
		return "export default function Keys() {\n  function show(ev) { " + body + " }\n  return <form><button onClick={" + handler + "}>Show</button></form>\n}"
	}
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{
		{"logs then hands over the event", path, keys(`ev => { console.log('x'); show(ev) }`, `ev.preventDefault()`), true},
		{"the function does not cancel", path, keys(`ev => show(ev)`, `save()`), false},
		{"another value is passed", path, keys(`ev => show(other)`, `ev.preventDefault()`), false},
		{"something else runs too", path, keys(`ev => { show(ev); go() }`, `ev.preventDefault()`), false},
	})
}

func TestAutocompleteOfAnotherPersonBeyondPlainHeadings(t *testing.T) {
	form := func(title string) string {
		return `<form><` + title + `>Add New User</` + title + `>` + strings.Repeat("\n<br>", 8) + `<input name="firstName" placeholder="First name"><input type="password" name="password"></form>`
	}
	const path = "/app/src/people.component.html"
	checkEvidence(t, "a11y-input-missing-autocomplete", []evidenceExample{
		{"card title of a component library", path, form("mat-card-title"), true},
		{"plain text", path, form("span"), false},
	})
	email := `<form><input type="email" name="email" placeholder="Your address"></form>`
	named := `<form><input type="email" name="email" placeholder="Email"></form>`
	checkEvidence(t, "a11y-input-missing-autocomplete", []evidenceExample{
		{"an administrator's user edit form named after the profile", "/app/admin/pages/userEdit.html",
			strings.Replace(named, "<form>", `<form name="editProfileForm">`, 1), true},
		{"an administrator's vendor account", "/app/src/admin/VendorAccount.vue", `<template>` + named + `</template>`, true},
		{"a vendor's own account", "/app/src/VendorAccount.vue", `<template>` + email + `</template>`, false},
	})
}
