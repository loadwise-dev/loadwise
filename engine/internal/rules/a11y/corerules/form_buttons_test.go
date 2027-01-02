package corerules_test

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestButtonTypeInDisabledFieldset(t *testing.T) {
	const jsx, vue, svelte = "/app/Form.tsx", "/app/Form.vue", "/app/Form.svelte"
	const button = `<button onClick={add}>Add</button>`
	for _, example := range []struct {
		page, markup string
		want         int
	}{
		{jsx, `<fieldset disabled>` + button + `</fieldset>`, 0},
		{jsx, `<fieldset disabled><div>` + button + `</div></fieldset>`, 0},
		{jsx, `<fieldset disabled><legend><span>` + button + `</span></legend></fieldset>`, 1},
		{jsx, `<fieldset disabled><legend>Name</legend><legend>` + button + `</legend></fieldset>`, 0},
		{jsx, `<fieldset disabled>{showName && <legend>Name</legend>}<legend>` + button + `</legend></fieldset>`, 1},
		{jsx, `<fieldset disabled><fieldset disabled><legend>` + button + `</legend></fieldset></fieldset>`, 0},
		{jsx, `<fieldset disabled={saving}>` + button + `</fieldset>`, 1},
		{jsx, `<fieldset disabled={false}>` + button + `</fieldset>`, 1},
		{jsx, `<fieldset disabled {...props}>` + button + `</fieldset>`, 1},
		{jsx, `<fieldset aria-disabled="true">` + button + `</fieldset>`, 1},
		{vue, `<fieldset disabled><button @click="add">Add</button></fieldset>`, 0},
		{vue, `<fieldset :disabled="saving"><button @click="add">Add</button></fieldset>`, 1},
		{svelte, `<fieldset disabled><button on:click={add}>Add</button></fieldset>`, 0},
		{svelte, `<fieldset disabled={saving}><button on:click={add}>Add</button></fieldset>`, 1},
	} {
		source := "<form>" + example.markup + "</form>"
		switch example.page {
		case jsx:
			source = "export const Form = () => " + source
		case vue:
			source = "<template>" + source + "</template>"
		}
		if got := countFindings(map[string]string{example.page: source}, example.page, "a11y-button-missing-type"); got != example.want {
			t.Errorf("%s: got %d findings, want %d", source, got, example.want)
		}
	}
}

func TestButtonThatClosesADialogForm(t *testing.T) {
	const page = "/app/src/modal.component.html"
	const backdrop = `<form method="dialog" class="backdrop"><button (click)="close()">close</button></form>`
	for name, example := range map[string]struct {
		source string
		count  int
	}{
		"backdrop":            {backdrop, 0},
		"with a comment":      {strings.Replace(backdrop, "<button", "<!-- backdrop -->\n  <button", 1), 0},
		"ordinary form":       {strings.Replace(backdrop, `method="dialog"`, `method="post"`, 1), 1},
		"submit does work":    {strings.Replace(backdrop, `method="dialog"`, `method="dialog" (ngSubmit)="save()"`, 1), 1},
		"beside a field":      {strings.Replace(backdrop, "<button", "<input name=\"q\"><button", 1), 1},
		"beside a text":       {strings.Replace(backdrop, "<button", "{{ controls }}<button", 1), 1},
		"followed by another": {strings.Replace(backdrop, "</form>", `<button type="button">Copy</button></form>`, 1), 1},
	} {
		if got := countFindings(map[string]string{page: example.source}, page, "a11y-button-missing-type"); got != example.count {
			t.Errorf("%s: %d findings, want %d", name, got, example.count)
		}
	}
}

func TestUniAppButtonIsNoHtmlButton(t *testing.T) {
	const page = "/app/src/pages/pay.vue"
	const source = `<template><form @submit="save"><button @click="pay">Pay</button></form></template>`
	uniApp := map[string]string{page: source, "/app/src/pages.json": `{"pages":[]}`, "/app/src/manifest.json": `{"appid":""}`, "/app/src/App.vue": ""}
	for name, example := range map[string]struct {
		files map[string]string
		count int
	}{
		"uni-app":       {uniApp, 0},
		"web component": {map[string]string{page: source, "/app/src/manifest.json": "{}", "/app/src/App.vue": ""}, 1},
	} {
		if got := countFindings(example.files, page, "a11y-button-missing-type"); got != example.count {
			t.Errorf("%s: %d findings, want %d", name, got, example.count)
		}
	}
}

func TestDirectivesAndFormsThatDecideTheButtonType(t *testing.T) {
	const page = "/app/src/step.component.html"
	const adding = `<form #draft="ngForm"><input name="title" ngModel><button [disabled]="draft.invalid" (click)="addField()">Add</button></form>`
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{
		{"stepper next", page, `<form [formGroup]="form"><button matStepperNext (click)="next()">Next</button></form>`, true},
		{"stepper previous", page, `<form (ngSubmit)="save()"><button matStepperPrevious (click)="back()">Back</button></form>`, true},
		{"only submit disabled by its form", page, adding, true},
		{"formGroup validity", page, `<form [formGroup]="entry"><button [disabled]="busy || !entry.valid" (click)="addField()">Add</button></form>`, true},
		{"another form's validity", page, strings.Replace(adding, "draft.invalid", "other.invalid", 1), false},
		{"disabled while busy only", page, strings.Replace(adding, "draft.invalid", "busy", 1), false},
		{"disabled while valid", page, strings.Replace(adding, "draft.invalid", "!draft.invalid", 1), false},
		{"a second submit button", page, strings.Replace(adding, "</form>", `<button>Save</button></form>`, 1), false},
	})
}

func TestLargePageOfDialogFormsStaysFast(t *testing.T) {
	const page = "/app/public/edit.html"
	source := `<!DOCTYPE html><html lang="en"><body>` + strings.Repeat(`<form method="dialog"><button onclick="shut()">x</button></form>`, 3000) + "</body></html>"
	started := time.Now()
	countFindings(map[string]string{page: source}, page, "a11y-button-missing-type")
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Errorf("large page took %s", elapsed)
	}
}

func TestWebAppInsideAUniAppRepositoryKeepsItsButtons(t *testing.T) {
	const page = "/app/admin/src/Pay.vue"
	files := map[string]string{page: `<template><form @submit="save"><button @click="pay">Pay</button></form></template>`,
		"/app/pages.json": `{"pages":[]}`, "/app/manifest.json": `{"appid":""}`, "/app/App.vue": "",
		"/app/admin/package.json": "{}", "/app/admin/vite.config.ts": ""}
	if got := countFindings(files, page, "a11y-button-missing-type"); got != 1 {
		t.Errorf("%d findings, want 1", got)
	}
}

func TestExtensionFilesWithUniAppNamesKeepTheirButtons(t *testing.T) {
	const page = "/app/src/Options.vue"
	files := map[string]string{page: `<template><form @submit="save"><button @click="pay">Pay</button></form></template>`,
		"/app/src/pages.json": `{"options":"options.html"}`, "/app/src/manifest.json": `{"manifest_version":3}`, "/app/src/App.vue": ""}
	if got := countFindings(files, page, "a11y-button-missing-type"); got != 1 {
		t.Errorf("%d findings, want 1", got)
	}
}

func TestSelfClosingDialogButtonBesideOtherControls(t *testing.T) {
	const source = `export const A = ({ controls }) => <><form method="dialog"><button onClick={copy} />{controls}</form><form><button type="button">x</button></form></>`
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{{"controls after it", "/app/src/a.tsx", source, false}})
}

func TestDialogFormWithControlsWrittenOutside(t *testing.T) {
	const page = "/app/src/search.component.html"
	const source = `<input form="closer" name="q"><form id="closer" method="dialog"><button (click)="clear()">Clear</button></form>`
	for name, example := range map[string]struct {
		source string
		count  int
	}{
		"outside field": {source, 1},
		"another form":  {strings.Replace(source, `form="closer"`, `form="other"`, 1), 0},
	} {
		if got := countFindings(map[string]string{page: example.source}, page, "a11y-button-missing-type"); got != example.count {
			t.Errorf("%s: %d findings, want %d", name, got, example.count)
		}
	}
}

func TestSubmitButtonOutsideTheAngularForm(t *testing.T) {
	const source = `<form id="draft" [formGroup]="entry"><button [disabled]="entry.invalid" (click)="addField()">Add</button></form><button type="submit" form="draft">Save</button>`
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{{"outside submit", "/app/src/step.component.html", source, false}})
}

func TestSubmitComponentIsAnotherSubmitButton(t *testing.T) {
	const source = `<form [formGroup]="entry"><p-button type="submit" label="Save"></p-button><button [disabled]="entry.invalid" (click)="addField()">Add</button></form>`
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{{"component submit", "/app/src/step.component.html", source, false}})
}

func TestDisabledConditionThatDoesNotFollowValidity(t *testing.T) {
	const page = "/app/src/step.component.html"
	const adding = `<form #draft="ngForm"><button [disabled]="draft.invalid" (click)="addField()">Add</button></form>`
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{
		{"negated group", page, strings.Replace(adding, "draft.invalid", "!(draft.invalid)", 1), false},
		{"joined with another state", page, strings.Replace(adding, "draft.invalid", "searching && draft.invalid", 1), false},
		{"compared", page, strings.Replace(adding, "draft.invalid", "draft.invalid === false", 1), false},
		{"one alternative of several", page, strings.Replace(adding, "draft.invalid", "busy || draft.form.invalid || locked", 1), true},
	})
}

func TestStepperNextThatAlsoSubmits(t *testing.T) {
	const page = "/app/src/step.component.html"
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{
		{"runs the submit handler", page, `<form (ngSubmit)="save()"><button matStepperNext (click)="check()">Next</button></form>`, false},
		{"posts the page", page, `<form ngNoForm><button matStepperNext (click)="check()">Next</button></form>`, false},
	})
}

func TestButtonWithExplicitEmptyFormOwner(t *testing.T) {
	const html, jsx = "/app/index.html", "/app/Page.tsx"
	const ruleID = "a11y-button-missing-type"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{html, `<form><button form="" onclick="preview()">Preview</button></form>`, 0},
		{html, `<button form="" onclick="preview()">Preview</button>`, 0},
		{html, `<form id="order"></form><button form="order" onclick="preview()">Preview</button>`, 1},
		{html, `<form><button onclick="preview()">Preview</button></form>`, 1},
		{jsx, `const Page = () => <form><button form="" onClick={preview}>Preview</button></form>`, 0},
		{jsx, `const Page = () => <button form={""} onClick={preview}>Preview</button>`, 0},
		{jsx, `const Page = () => <button form={owner} onClick={preview}>Preview</button>`, 1},
		{jsx, `const Page = () => <form><button form={null} onClick={preview}>Preview</button></form>`, 1},
		{jsx, `const Page = () => <form><button onClick={preview}>Preview</button></form>`, 1},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}

func TestAButtonTypeTheBrowserDoesNotKnowSubmits(t *testing.T) {
	const ruleID = "a11y-button-missing-type"
	jsx := func(kind string) *template.MarkupDocument {
		return jsxComponentPage(`<form onSubmit={save}><input name="q" /><button ` + kind + ` onClick={open}>Open</button></form>`)
	}
	for kind, written := range map[string]string{
		`type=""`: `type=""`, `type="buton"`: `type="buton"`, `type=" button"`: `type=" button"`, `type={"link"}`: `type="link"`,
	} {
		messages := []string{}
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, jsx(kind)) {
			if finding.RuleID() == ruleID {
				messages = append(messages, finding.String("message"))
			}
		}
		if len(messages) != 1 || !strings.Contains(messages[0], written+", which the browser treats as submit,") || strings.Contains(messages[0], "no type") {
			t.Errorf("%s: %q", kind, messages)
		}
	}
	// A finding held for review names the written type too, so no fix adds a second one.
	cancelled := jsxComponentPage(`<form><button type="btn" onClick={(event) => { stop(event); event.preventDefault(); }}>Open</button></form>`)
	noEffect := jsxComponentPage(`<form><button type="btn" onClick={open}>Open</button></form>`)
	for _, document := range []*template.MarkupDocument{cancelled, noEffect} {
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
			if finding.RuleID() == ruleID && !strings.Contains(finding.String("message"), corerules.ReadAsSubmit) {
				t.Errorf("held finding: %q", finding.String("message"))
			}
		}
	}
	if reportsOf(noEffect, ruleID) != 1 {
		t.Error("a button in a form that runs nothing is not reported")
	}
	for _, kind := range []string{`type="button"`, `type="BUTTON"`, `type="submit"`, `type="reset"`, `type={kind}`, "type={`${kind}`}"} {
		if got := reportsOf(jsx(kind), ruleID); got != 0 {
			t.Errorf("%s: %d findings, want none", kind, got)
		}
	}
	const page = `<!doctype html><html lang="en"><body><form action="/save"><input name="q"><button type="{{ kind }}" onclick="open()">Open</button></form></body></html>`
	if got := reportsOf(template.TemplateDocument("page.html", page, template.DialectHTML, nil), ruleID); got != 0 {
		t.Errorf("server template: %d findings, want none", got)
	}
}
