package corerules_test

import "testing"

func TestBoundTabindexLiterals(t *testing.T) {
	const angular, vue, svelte = "/app/page.component.html", "/app/Page.vue", "/app/Page.svelte"
	const ruleID = "a11y-positive-tabindex"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{angular, `<button [tabIndex]="3">Open</button>`, 1},
		{angular, `<button [attr.tabindex]=" 4 ">Open</button>`, 1},
		{angular, `<button [tabIndex]="-1">Open</button>`, 0},
		{angular, `<button [tabIndex]="toggled ? 3 : -1">Open</button>`, 0},
		{vue, `<template><button :tabindex="2">Open</button></template>`, 1},
		{vue, `<template><button v-bind:tabindex="2">Open</button></template>`, 1},
		{vue, `<template><button :tabindex="0">Open</button></template>`, 0},
		{vue, `<template><button :tabindex="2 - offset">Open</button></template>`, 0},
		{vue, `<template><button :tabindex="2" v-bind="attrs">Open</button></template>`, 0},
		{vue, `<template><button v-bind="attrs" :tabindex="2">Open</button></template>`, 1},
		{vue, `<template><button :tabindex="2" :[key]="value">Open</button></template>`, 0},
		{vue, `<template><button :tabindex="2" v-on="events">Open</button></template>`, 1},
		{svelte, `<button tabindex={3}>Open</button>`, 1},
		{svelte, `<button tabindex={offset}>Open</button>`, 0},
		{svelte, `<button tabindex={3} {...rest}>Open</button>`, 0},
		{svelte, `<button {...rest} tabindex={3}>Open</button>`, 1},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}

func TestNullImageAltBindings(t *testing.T) {
	const vue, svelte = "/app/Page.vue", "/app/Page.svelte"
	const ruleID = "a11y-img-missing-alt"
	for _, example := range []struct {
		page, source string
		want         int
	}{
		{vue, `<template><img src="chart.png" :alt="null" /></template>`, 1},
		{vue, `<template><img src="chart.png" v-bind:alt=" null " /></template>`, 1},
		{vue, `<template><img :alt.attr="null" /></template>`, 1},
		{vue, `<template><img v-bind:alt.attr="null" /></template>`, 1},
		{vue, `<template><img :alt.attr="name" /></template>`, 0},
		{vue, `<template><img :alt.prop="null" /></template>`, 0},
		{vue, `<template><img v-bind:alt.custom="null" /></template>`, 0},
		{vue, `<template><img :alt="'null'" /></template>`, 0},
		{vue, `<template><img alt="null" /></template>`, 0},
		{vue, `<template><img :alt="''" /></template>`, 0},
		{vue, `<template><img :alt="ready ? name : null" /></template>`, 0},
		{vue, `<template><img :alt="null" v-bind="attrs" /></template>`, 0},
		{vue, `<template><img :alt="null" role="presentation" /></template>`, 0},
		{vue, `<template><Picture :alt="null" /></template>`, 0},
		{svelte, `<img src="chart.png" alt={null} />`, 1},
		{svelte, `<img src="chart.png" alt={ null } />`, 1},
		{svelte, `<img alt={'null'} />`, 0},
		{svelte, `<img alt="null" />`, 0},
		{svelte, `<img alt="" />`, 0},
		{svelte, `<img alt={name} />`, 0},
		{svelte, `<img {...attrs} alt={null} />`, 0},
		{svelte, `<img alt={null} aria-label="Chart" />`, 0},
		{svelte, `<Picture alt={null} />`, 0},
	} {
		if got := countFindings(map[string]string{example.page: example.source}, example.page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.source, got, example.want)
		}
	}
}

func TestAutocompleteInDisabledFieldset(t *testing.T) {
	const page = "/app/Page.tsx"
	const field = `<input name="email" type="email" />`
	const htmlPage = "/app/page.html"
	const stringFalse = `<fieldset disabled="false">` + field + `</fieldset>`
	if got := countFindings(map[string]string{htmlPage: stringFalse}, htmlPage, "a11y-input-missing-autocomplete"); got != 0 {
		t.Errorf("HTML disabled attribute: got %d findings, want 0", got)
	}
	for _, example := range []struct {
		markup string
		want   int
	}{
		{`<fieldset disabled>` + field + `</fieldset>`, 0},
		{`<fieldset disabled><div>` + field + `</div></fieldset>`, 0},
		{`<fieldset disabled><legend>` + field + `</legend></fieldset>`, 1},
		{`<fieldset disabled><legend>Name</legend><legend>` + field + `</legend></fieldset>`, 0},
		{`<fieldset disabled>{showName && <legend>Name</legend>}<legend>` + field + `</legend></fieldset>`, 1},
		{`<fieldset disabled><Intro /><legend>` + field + `</legend></fieldset>`, 1},
		{`<fieldset disabled><fieldset disabled><legend>` + field + `</legend></fieldset></fieldset>`, 0},
		{`<fieldset disabled={saving}>` + field + `</fieldset>`, 1},
		{stringFalse, 0},
		{`<fieldset disabled={false}>` + field + `</fieldset>`, 1},
		{`<fieldset>` + field + `</fieldset>`, 1},
	} {
		source := "export const Form = () => " + example.markup
		if got := countFindings(map[string]string{page: source}, page, "a11y-input-missing-autocomplete"); got != example.want {
			t.Errorf("%s: got %d findings, want %d", example.markup, got, example.want)
		}
	}
}

func TestNullAndOverriddenProps(t *testing.T) {
	const page = "/app/Page.tsx"
	const tabindex, aria, zoom = "a11y-positive-tabindex", "a11y-invalid-aria", "a11y-viewport-zoom-disabled"
	const lang, checked, button = "a11y-html-missing-lang", "a11y-aria-role-missing-checked", "a11y-button-missing-type"
	for _, example := range []struct {
		markup, ruleID string
		want           int
	}{
		{`<button tabIndex={4} {...{tabIndex: 0}}>Open</button>`, tabindex, 0},
		{`<button {...{tabIndex: 0}} tabIndex={4}>Open</button>`, tabindex, 1},
		{`<button tabIndex={4} {...{title: "Side"}}>Open</button>`, tabindex, 1},
		{`<button tabIndex={4} {...{[key]: 0}}>Open</button>`, tabindex, 0},
		{`<button tabIndex={4} {...{["tabIndex"]: 0}}>Open</button>`, tabindex, 0},
		{`<button tabIndex={4} {...other}>Open</button>`, tabindex, 0},
		{`<button tabIndex={4} {...{tabIndex: 2, ...other}}>Open</button>`, tabindex, 0},
		{`<button tabIndex={0} {...{...other, tabIndex: 2}}>Open</button>`, tabindex, 1},
		{`<button tabIndex={0} {...{[key]: 0, tabIndex: 2}}>Open</button>`, tabindex, 1},
		{`<button tabIndex={4} {...{tabIndex: active ? 3 : -1}}>Open</button>`, tabindex, 0},
		{`<div role="badrole" {...{role: "button"}} />`, aria, 0},
		{`<div role="buton" {...props} />`, aria, 1},
		{`<div role="buton" {...{role: getRole()}} />`, aria, 0},
		{`<div role="buton" {...{role: "button"}} {...props} />`, aria, 0},
		{`<div role="buton" {...props} {...{role: "button"}} />`, aria, 0},
		{`<div role="buton" {...{[key]: "button"}} />`, aria, 1},
		{`<div role="button" {...{role: "badrole"}} />`, aria, 1},
		{`<div role="button" {...{role: "badrole"}} {...props} />`, aria, 1},
		{`<div role="button" {...props} {...{role: "badrole"}} />`, aria, 1},
		{`<div {...{role: "button"}} role="badrole" />`, aria, 1},
		{`<meta name="viewport" content="user-scalable=no" {...{content: "width=device-width"}} />`, zoom, 0},
		{`<html lang={null}><body>Page</body></html>`, lang, 1},
		{`<html lang={locale}><body>Page</body></html>`, lang, 0},
		{`<div role="switch" aria-checked={null} />`, checked, 1},
		{`<div role="switch" aria-checked={false} />`, checked, 0},
		{`<div role="switch" aria-checked={ready ? false : true} />`, checked, 0},
		{`<form><button type={null} onClick={save}>Save</button></form>`, button, 1},
		{`<form><button type={intent} onClick={save}>Save</button></form>`, button, 0},
		{`<input name="email" type="email" autoComplete={null} />`, "a11y-input-missing-autocomplete", 1},
		{`<a href={null}>Click here</a>`, "a11y-link-text-not-descriptive", 0},
		{`<button onClick={save} form={null}>Save</button>`, button, 0},
		{`<button>{null}</button>`, "a11y-button-missing-name", 1},
		{`<button>{false}</button>`, "a11y-button-missing-name", 1},
		{`<button>{true}</button>`, "a11y-button-missing-name", 1},
		{`<button children={null} />`, "a11y-button-missing-name", 1},
		{`<button children={0} />`, "a11y-button-missing-name", 0},
		{`<button>{0}</button>`, "a11y-button-missing-name", 0},
		{`<button>{available ? "Run" : null}</button>`, "a11y-button-missing-name", 0},
		{`<button>{void markSeen()}</button>`, "a11y-button-missing-name", 1},
		{`<svg role="img"><title>{false}</title></svg>`, "a11y-svg-image-missing-name", 1},
		{`<svg role="img"><title>{label}</title></svg>`, "a11y-svg-image-missing-name", 0},
		{`<svg role="img"><title children="Chart" /></svg>`, "a11y-svg-image-missing-name", 0},
		{`<svg role="img"><title children={null} /></svg>`, "a11y-svg-image-missing-name", 1},
		{`<svg role="img"><title children="Chart">{null}</title></svg>`, "a11y-svg-image-missing-name", 1},
		{`<svg role="img"><title children="Chart">{/* unused */}</title></svg>`, "a11y-svg-image-missing-name", 0},
		{`<svg role="img"><title children="Chart"> </title></svg>`, "a11y-svg-image-missing-name", 1},
		{"<svg role=\"img\"><title children=\"Chart\">\n  </title></svg>", "a11y-svg-image-missing-name", 0},
		{`<svg role="img" children={<title>Chart</title>} />`, "a11y-svg-image-missing-name", 0},
		{`<svg role="img" data-icon={<title>Chart</title>} />`, "a11y-svg-image-missing-name", 1},
		{`<svg role="img" children={<title>Chart</title>}><path /></svg>`, "a11y-svg-image-missing-name", 1},
		{`<img src="face.png" aria-hidden={null}/>`, "a11y-img-missing-alt", 1},
		{`<img src="face.png" aria-hidden={visibility}/>`, "a11y-img-missing-alt", 0},
		{`<div aria-hidden="true"><button tabIndex={null}>Save</button></div>`, "a11y-aria-hidden-focus", 1},
		{`<button children=" "/>`, "a11y-button-missing-name", 1},
		{`<button children="Save">{null}</button>`, "a11y-button-missing-name", 1},
		{`<button children="Save"> </button>`, "a11y-button-missing-name", 1},
		{`<button children="Save">{/* comment */}</button>`, "a11y-button-missing-name", 0},
		{`<button children={""}/>`, "a11y-button-missing-name", 1},
		{`<button tabIndex={3} {...null}>Save</button>`, tabindex, 1},
		{`<button {...{tabIndex:3}}>Save</button>`, tabindex, 1},
		{`<span role={null} onClick={toggle}>Save</span>`, "a11y-clickable-non-interactive", 1},
	} {
		files := map[string]string{page: "const Page = () => " + example.markup}
		if got := countFindings(files, page, example.ruleID); got != example.want {
			t.Errorf("%q: got %d %s findings, want %d", example.markup, got, example.ruleID, example.want)
		}
	}
}
