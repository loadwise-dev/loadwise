package corerules_test

import "testing"

func TestHiddenFieldThatStylesOrScriptMayShow(t *testing.T) {
	const page = "/app/src/Upload.vue"
	upload := func(styles, script string) string {
		return `<template><div class="upload"><input hidden type="text" /></div></template>` + script + styles
	}
	const plain = `<style>.upload { color: red }</style>`
	react := func(styles string) string {
		return "export function Upload() { return <div><input name=\"a\" hidden readOnly />" + styles + "</div> }"
	}
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"plain styles", page, upload(plain, ""), true},
		{"root variables", page, upload(`<style>:root { --gap: 1px } .upload:hover { color: red }</style>`, ""), true},
		{"pseudo-class descendant", page, upload(`<style>.upload :not(label) { display: block }</style>`, ""), false},
		{"first child descendant", page, upload(`<style>.upload :first-child { display: block }</style>`, ""), false},
		{"indented styles", page, upload("<style lang=\"sass\">\n.upload\n  input\n    display: block\n</style>", ""), false},
		{"loaded styles", page, upload(`<style src="./upload.css"></style>`, ""), false},
		{"shown by script", page, upload(plain, `<script>onMounted(() => { root.value.querySelector('input').hidden = false })</script>`), false},
		{"attribute removed by script", page, upload(plain, `<script>onMounted(() => { root.value.firstChild.removeAttribute('hidden') })</script>`), false},
		{"written styles in jsx", "/app/src/Upload.tsx", react("<style>{`.upload { color: red }`}</style>"), true},
		{"styles from a variable in jsx", "/app/src/Upload.tsx", react("<style>{theme}</style>"), false},
	})
}

func TestTextareaThatCodeMirrorMayNotReplace(t *testing.T) {
	const page = "/app/src/Code.vue"
	code := func(script string) string {
		return `<template><div><textarea ref="source"></textarea></div></template><script>` + script + `</script>`
	}
	mounted := func(body string) string {
		return code("export default { mounted() {\n" + body + "\n} }")
	}
	const call = "this.editor = CodeMirror.fromTextArea(this.$refs.source, {})"
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"always", page, mounted(call), true},
		{"when the element exists", page, mounted("if (!this.$refs.source) return\n" + call), true},
		{"built once", page, mounted("if (!this.editor) {\n" + call + "\n}"), true},
		{"after an unrelated block", page, mounted("if (this.dark) {\n this.theme = 'night'\n}\n" + call), true},
		{"below sample code in the page", page, `<template><div><textarea ref="source">/* open</textarea></div></template>
<script lang="ts">
const editor = CodeMirror.fromTextArea(source.value, {})
</script>`, true},
		{"in a line comment", page, mounted("// " + call), false},
		{"in a block comment", page, mounted("/* " + call + " */"), false},
		{"in a branch", page, mounted("if (!isMobile) {\n" + call + "\n}"), false},
		{"in the other branch", page, mounted("if (isMobile) {\n focus()\n} else {\n" + call + "\n}"), false},
		{"after a condition", page, mounted("if (!isMobile) " + call), false},
		{"after a condition on its own line", page, mounted("if (!isMobile)\n " + call), false},
		{"after an early return", page, mounted("if (isMobile) return\n" + call), false},
		{"after a click", page, code("button.addEventListener('click', () => {\n" + call + "\n})"), false},
		{"another variable of that name", page, code("const source = document.querySelector('#other')\nCodeMirror.fromTextArea(source, {})"), false},
	})
}

func TestArrowWhoseFunctionMayNotCancel(t *testing.T) {
	const path = "/app/src/Keys.tsx"
	keys := func(declarations string) string {
		return "export default function Keys() {\n" + declarations + "\n  return <form><button onClick={ev => { console.log('x'); show(ev) }}>Show</button></form>\n}"
	}
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{
		{"always", path, keys("function show(ev) { ev.preventDefault(); save() }"), true},
		{"arrow function", path, keys("const show = (ev) => { ev.preventDefault(); save() }"), true},
		{"under a condition", path, keys("function show(ev) { if (locked) ev.preventDefault(); save() }"), false},
		{"after waiting", path, keys("async function show(ev) {\n await save()\n ev.preventDefault() }"), false},
		{"in a comment", path, keys("function show(ev) {\n // ev.preventDefault()\n save() }"), false},
		{"a second function of that name", path, keys("function show(ev) { ev.preventDefault() }") + "\nfunction Other() {\n function show(ev) { save() }\n}", false},
	})
}

func TestFormWithTwoSubmitHandlers(t *testing.T) {
	const page = "/app/src/join.component.html"
	files := map[string]string{
		page:                         `<form (submit)="save()" (ngSubmit)="stay($event)"><button (click)="pick()">Pick</button></form>`,
		"/app/src/join.component.ts": "export class Join {\n  stay(event) {\n    event.preventDefault()\n  }\n}\n",
	}
	expectContext(t, files, page, "a11y-button-missing-type", false)
}

func TestAutocompleteOfOnesOwnDetailsNearAdministration(t *testing.T) {
	const form = `<form><input type="email" name="email" placeholder="Email"></form>`
	const vue = `<template>` + form + `</template>`
	titled := func(title string) string {
		return `<Card><CardTitle>` + title + `</CardTitle>` + "\n\n\n\n\n\n" + form + `</Card>`
	}
	checkEvidence(t, "a11y-input-missing-autocomplete", []evidenceExample{
		{"administrator edits a vendor", "/app/src/admin/pages/VendorAccount.vue", vue, true},
		{"seller in the seller's administration", "/app/seller-admin/src/Profile.vue", vue, false},
		{"copied admin package", "/app/resources/views/vendor/admin/register.html", form, false},
		{"administrator creates a user", "/app/admin/userCreate/account.html", form, false},
		{"administrator edits the own profile", "/app/admin/user/edit-profile.html", form, false},
		{"title naming another user", "/app/src/People.vue", `<template>` + titled("Create new user") + `</template>`, true},
		{"title naming the visitor's role", "/app/src/Join.vue", `<template>` + titled("Become a member") + `</template>`, false},
	})
}
