package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func clickableVerdict(document *template.MarkupDocument) string {
	verdict := "none"
	// The wrapper is the first finding: it starts ahead of the elements inside and after it.
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() != "a11y-clickable-non-interactive" {
			continue
		}
		if finding.String("contextualReason") != "" {
			return "contextual"
		}
		return "shown"
	}
	return verdict
}

func TestAnotherKeyboardPathMakesAClickableElementContextual(t *testing.T) {
	const state = "function follow(e) {\n  e.currentTarget.querySelector('a')?.click()\n}\nconst [open, setOpen] = useState(false); const toggle = wide ? () => setOpen(!open) : other; "
	const backdrop = `<div className="fixed inset-0 z-30" onClick={() => setOpen(false)} />`
	for source, want := range map[string]string{
		`<div onClick={pick}><VBtn><img alt="ann" /></VBtn></div>`:                            "contextual",
		`<div onClick={pick}><a href="/x">x</a></div>`:                                        "shown",
		`<div onClick={follow}><h3>x</h3><a href="/x">x</a></div>`:                            "contextual",
		`<div onClick={pick}><button onClick={remove}>x</button></div>`:                       "shown",
		`<div onClick={pick}><IconBtn onClick={remove} /></div>`:                              "shown",
		`<div onClick={pick}><a className="x">name</a></div>`:                                 "shown",
		`<div onClick={pick}><Menu><button>x</button></Menu></div>`:                           "shown",
		`<div onClick={pick}>{more && <button>x</button>}</div>`:                              "shown",
		`<div onClick={pick}><Button icon={Parse} /></div>`:                                   "shown",
		`<div onClick={pick}><UnsplashButton href="/x">like</UnsplashButton></div>`:           "shown",
		`<div onClick={pick} dangerouslySetInnerHTML={{__html: html}} />`:                     "shown",
		`<div onClick={openLink} dangerouslySetInnerHTML={{__html: html}} />`:                 "contextual",
		`<><` + backdrop[1:] + `<Button onClick={toggle}>x</Button></>`:                       "contextual",
		`<><` + backdrop[1:] + `<button aria-label="Close menu" onClick={hide}>x</button></>`: "contextual",
		`<>` + backdrop + `<button onClick={save}>x</button></>`:                              "shown",
		backdrop: "shown",
		`<><` + backdrop[1:] + `<button onClick={() => setOpen(true)}>x</button></>`:                            "shown",
		`<div onClick={pick}><CopyButton value={id}>x</CopyButton></div>`:                                       "shown",
		`<div onClick={pick}><slot><button>x</button></slot></div>`:                                             "shown",
		`<><div className="fixed" onClick={() => setOpen(false)} /><button onClick={toggle} /></>`:              "shown",
		`<><div className="fixed inset-0" onClick={() => setOpen(false)}>x</div><button onClick={toggle} /></>`: "shown",
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"},
			state+"export const Row = () => "+source+";", core.ScriptKindTSX)
		if got := clickableVerdict(a11ycore.JSXDocument(file, "row.tsx")); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}

func TestAVueBackdropNeedsAnotherWayToClose(t *testing.T) {
	const backdrop = `<div v-if="open" class="md:hidden fixed inset-0" @click="open = false" />`
	for source, want := range map[string]string{
		`<template>` + backdrop + `<button :aria-label="$t('close_panel')" @click="hide">x</button></template>`: "contextual",
		`<template>` + backdrop + `<ButtonBase @click="open = false" /></template>`:                             "contextual",
		"<script setup>onKeyStroke('Escape', hide)</script><template>" + backdrop + `</template>`:               "contextual",
		`<template>` + backdrop + `<button @click="save">x</button></template>`:                                 "shown",
		`<template><article v-html="html" @click="openLink" /></template>`:                                      "contextual",
		`<template><article v-html="html" @click="enableEditMode" /></template>`:                                "shown",
	} {
		document := template.TemplateDocument("row.vue", source, template.DialectVue, nil)
		if got := clickableVerdict(document); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}

func TestVueWrapperAndControlShareAnAction(t *testing.T) {
	const open = `<div @click="options.active = !options.active">`
	const close = `</div>`
	const pick = `pick($event.currentTarget.id)`
	for source, want := range map[string]string{
		open + `<NcSwitch :checked="options.active" />` + close:                                                       "contextual",
		`<div v-on:click="on=!on"><Checkbox v-bind:checked="on" /></div>`:                                             "contextual",
		open + `<NcButton @click.stop="options.active = !options.active" />` + close:                                  "contextual",
		`<div @click="toggle(row)"><span><FormCheckbox @click.stop @update:model-value="toggle(row)" /></span></div>`: "contextual",
		open + `<span inert><NcSwitch :checked="options.active" /></span>` + close:                                    "shown",
		`<div @click="save"><Checkbox @click.stop @update:model-value.once="save" /></div>`:                           "shown",
		`<div id="a" @click="` + pick + `"><button id="b" @click.stop="` + pick + `">B</button></div>`:                "shown",
		open + `<NcSwitch :checked="options.active" loading />` + close:                                               "shown",
		open + `<NcSwitch :checked="options.active" v-bind="props" />` + close:                                        "shown",
		open + `<NcSwitch :checked="options.active" style="display:none" />` + close:                                  "shown",
		open + `<span hidden><NcSwitch :checked="options.active" /></span>` + close:                                   "shown",
		open + `<NcSwitch :checked="options.active" @keydown.prevent="save" />` + close:                               "shown",
		open + `<NcButton @click.stop="options.active = !options.active" @change="save" />` + close:                   "shown",
		open + `<NcButton @click.stop="options.active = !options.active" :disabled="busy" />` + close:                 "shown",
		`<div @click.prevent="on=!on"><Checkbox :checked="on" /></div>`:                                               "shown",
		`<div @click="on=!on" @click.capture="audit"><Checkbox :checked="on" /></div>`:                                "shown",
		open + `<NcSwitch :checked="options.other" />` + close:                                                        "shown",
		open + `<NcSwitch checked="options.active" />` + close:                                                        "shown",
		open + `<NcSwitch v-model:checked="options.active" />` + close:                                                "shown",
		open + `<NcSwitch :checked="options.active" v-if="busy" />` + close:                                           "shown",
		open + `<NcSwitch :checked="options.active" v-show="busy" />` + close:                                         "shown",
		open + `<NcSwitch :checked="options.active" disabled />` + close:                                              "shown",
		open + `<NcSwitch :checked="options.active" tabindex="-1" />` + close:                                         "shown",
		open + `<NcSwitch :checked="options.active" @click.stop />` + close:                                           "shown",
		open + `<NcSwitch :checked="options.active" @update:checked="save" />` + close:                                "shown",
		open + `<NcButton @click.stop="save" />` + close:                                                              "shown",
		`<div @click.self="on=!on"><Checkbox :checked="on" /></div>`:                                                  "shown",
		`<div @click="on=!on; save()"><Checkbox :checked="on" /></div>`:                                               "shown",
		`<div @click="toggle(row)"><FormCheckbox @click.stop @update:model-value="toggle(other)" /></div>`:            "shown",
	} {
		document := template.TemplateDocument("row.vue", source, template.DialectVue, nil)
		if got := clickableVerdict(document); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}
