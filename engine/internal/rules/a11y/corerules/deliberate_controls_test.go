package corerules_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// projectFindings are the findings of one rule on a page of a small project.
func projectFindings(files map[string]string, page, ruleID string) []*rule.Finding {
	mapped := map[string]any{}
	for file, source := range files {
		mapped[file] = source
	}
	project := vfstest.FromMap(mapped, true)
	var document *template.MarkupDocument
	if strings.HasSuffix(page, ".tsx") {
		parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: page}, files[page], core.ScriptKindTSX)
		document = a11ycore.JSXDocument(parsed, page)
	} else {
		document = coreautofocustemplate.MarkupDocument(project, page, files[page], nil)
	}
	return slices.DeleteFunc(corerules.CheckMarkupInFileSystem(project, document), func(finding *rule.Finding) bool {
		return finding.RuleID() != ruleID
	})
}

func countFindings(files map[string]string, page, ruleID string) int {
	return len(projectFindings(files, page, ruleID))
}

// expectContext checks whether the one finding of a rule in a project file is context or still reported.
func expectContext(t *testing.T, files map[string]string, page, ruleID string, contextual bool) {
	t.Helper()
	findings := projectFindings(files, page, ruleID)
	for _, finding := range findings {
		if got := finding.String("contextualReason") != ""; got != contextual {
			t.Errorf("%s %q: contextual = %v, want %v (%s)", page, files[page], got, contextual, finding.String("contextualReason"))
		}
	}
	if len(findings) != 1 {
		t.Errorf("%s %q: %d findings of %s", page, files[page], len(findings), ruleID)
	}
}

func TestControlsDecidedElsewhereAreContext(t *testing.T) {
	const label, button, autofill = "a11y-missing-form-label", "a11y-button-missing-type", "a11y-input-missing-autocomplete"
	const picker = `export const F = () => { const chooser = useRef(null); return <div><button type="button" onClick={() => chooser.current?.click()}>Pick</button><input type="file" ref={chooser} /></div> }`
	const plainPicker = `export const F = () => { const chooser = useRef(null); return <div><input type="file" ref={chooser} /></div> }`
	const vue = `<script setup>const draft = defineModel()</script><template><input type="text" v-model="draft" /></template>`
	for _, example := range []struct {
		page, source, rule string
		contextual         bool
	}{
		{"/p/Upload.tsx", picker, label, true},
		{"/p/Upload.tsx", plainPicker, label, false},
		{"/p/Upload.tsx", strings.Replace(picker, "chooser.current?.click()", "otherchooser.current?.click()", 1), label, false},
		{"/p/Upload.vue", `<template><div><input type="file" ref="chooser" /><a @click="$refs.chooser.click()">Add</a></div></template>`, label, true},
		{"/p/Field.vue", vue, label, true},
		{"/p/Field.vue", strings.Replace(vue, "defineModel()", "computed(read)", 1), label, false},
		{"/p/Field.vue", `<template><input type="text" /></template>`, label, false},
		{"/p/Upload.tsx", strings.Replace(picker, "ref={chooser}", `ref={chooser} className="dn"`, 1), label, true},
		{"/p/Upload.tsx", strings.Replace(picker, "ref={chooser}", `ref={chooser} className="wide"`, 1), label, false},
		{"/p/Upload.tsx", "const unseen = { display: 'none' };" + strings.Replace(picker, "ref={chooser}", `ref={chooser} style={unseen}`, 1), label, true},
		{"/p/Upload.tsx", "const seen = { display: 'block' };" + strings.Replace(picker, "ref={chooser}", `ref={chooser} style={seen}`, 1), label, false},
		{"/p/Field.vue", vue + `<script>export default { inheritAttrs: false }</script>`, label, false},
		{"/p/Field.vue", `<template><div><input type="text" /></div></template>`, label, false},
		{"/p/Field.vue", `<template><input type="text" /><span></span></template>`, label, false},
		{"/p/Mail.vue", `<template><input type="email" name="email" v-model="modelValue" /></template>`, autofill, true},
		{"/p/Editor.tsx", `export const F = () => <div><select className="ql-size"><option>a</option></select></div>`, label, true},
		{"/p/Editor.tsx", `export const F = () => <div><select className="size"><option>a</option></select></div>`, label, false},
		{"/p/page.html", `<form><button onclick="return leave()">Leave</button></form>`, button, true},
		{"/p/page.html", `<form><button onclick="leave()">Leave</button></form>`, button, false},
	} {
		expectContext(t, map[string]string{example.page: example.source}, example.page, example.rule, example.contextual)
	}
}

func TestHandlerInADifferentlyNamedComponentClass(t *testing.T) {
	const page = `<form><button (click)="pick($event, 1)">One</button></form>`
	for source, contextual := range map[string]bool{
		"@Component({templateUrl: './view.html'})\nclass Picker {\n  pick(event: Event, n: number): void {\n    event.preventDefault();\n  }\n}": true,
		"@Component({templateUrl: './view.html'})\nclass Picker {\n  pick(event: Event, n: number): void {\n    this.chosen = n;\n  }\n}":        false,
		"@Component({templateUrl: './other.html'})\nclass Picker {\n  pick(event: Event) {\n    event.preventDefault();\n  }\n}":                 false,
	} {
		expectContext(t, map[string]string{"/p/view.html": page, "/p/picker.component.ts": source}, "/p/view.html", "a11y-button-missing-type", contextual)
	}
}

func TestFieldsFilledFromStoredRecords(t *testing.T) {
	const autofill = "a11y-input-missing-autocomplete"
	const page = `<form [formGroup]="details"><input type="email" formControlName="email"></form>`
	for class, contextual := range map[string]bool{
		"this.details = this.fb.group({ email: [person ? person.email : ''] });": true,
		"this.details.patchValue({email: this.record?.email});":                  true,
		"this.details.patchValue({email: this.currentUser?.email});":             false,
		"this.details.patchValue({email: this.myProfile.email});":                false,
		"this.details.patchValue({email: this.account.email});":                  true,
		"this.details = this.fb.group({ email: ['', Validators.required] });":    true,
		"this.api.signUp({ email: this.details.value.email });":                  false,
		"this.details = this.fb.group({ email: [this.data.email] });":            true,
		"this.details = this.fb.group({ email: ['', Validators.email] });":       true,
		"class A { @Input() details: FormGroup; @Input() isEdit: boolean; }":     true,
		"class A { @Input() details: FormGroup; @Input() title: string; }":       true,
		"class A { details: FormGroup; @Input() isEdit: boolean; }":              true,
	} {
		files := map[string]string{"/p/card.component.html": page, "/p/card.component.ts": class}
		expectContext(t, files, "/p/card.component.html", autofill, contextual)
	}
}

func TestTestInputAndStyleGuidePagesAreContext(t *testing.T) {
	const page = `<html lang="en"><body><img src="a.png"></body></html>`
	for _, example := range []struct {
		page       string
		others     map[string]string
		contextual bool
	}{
		{"/p/testing/pages/broken.html", map[string]string{"/p/testing/tests/run.js": ""}, true},
		{"/p/lib/testdata/broken.html", nil, true},
		// Documentation about testing is a page people visit.
		{"/p/docs/testing/index.html", map[string]string{"/p/docs/testing/intro.md": ""}, false},
		{"/p/client/styleguide.html", map[string]string{"/p/client/styleguide.js": `route("styleguide", { path: "/styleguide" })`}, true},
		{"/p/site/styleguide.html", nil, false},
	} {
		files := map[string]string{example.page: page, "/p/package.json": "{}"}
		for file, source := range example.others {
			files[file] = source
		}
		expectContext(t, files, example.page, "a11y-img-missing-alt", example.contextual)
	}
}
