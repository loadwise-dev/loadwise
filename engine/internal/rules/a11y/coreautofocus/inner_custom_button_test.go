package coreautofocus_test

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const tabAroundButton = `<li (click)="offline || openTab()"><a role="button" tabindex="0" (keydown.enter)="offline || openTab()">Preview</a></li>`

func tabDocument(source string) *template.MarkupDocument {
	return template.TemplateDocument("tabs.component.html", source, template.DialectAngular, nil)
}

func TestMouseAreasAroundACustomButton(t *testing.T) {
	checkFocusSamples(t, []focusSample{
		{"the template repeats the action on Enter", tabAroundButton, map[string]string{
			`(keydown.enter)="offline || openTab()"`: `(keydown.enter)="openMenu()"`,
			`(keydown.enter)`:                        `(keydown.space)`,
			`tabindex="0" `:                          ``,
			`(keydown.enter)=`:                       `(keydown.shift.enter)=`,
			`<a role="button"`:                       `<a *ngFor="let tab of tabs" role="button"`,
			`<a `:                                    `<a *ngIf="ready" `,
		}},
		{"an expression without the event", `<li (click)="pick(1)"><a role="button" tabindex="0" (keyup.enter)="pick(1)">P</a></li>`, map[string]string{
			`(click)="pick(1)"><a role="button" tabindex="0" (keyup.enter)="pick(1)"`: `(click)="pick($event)"><a role="button" tabindex="0" (keyup.enter)="pick($event)"`,
		}},
	}, tabDocument)
}

func TestLongListOfMouseAreas(t *testing.T) {
	source := strings.Repeat(tabAroundButton+"\n", 5000)
	started := time.Now()
	assertClickContext(t, tabDocument(source), true)
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("5000 rows took %s", elapsed)
	}
}

const vueRowAroundButton = `<template><li @click="openTab(tab)"><a role="button" tabindex="0" @keydown.enter.prevent="openTab(tab)">P</a></li></template>`

func TestMouseAreasAroundAVueCustomButton(t *testing.T) {
	checkFocusSamples(t, []focusSample{
		{"the template repeats the action on Enter", vueRowAroundButton, map[string]string{
			`@keydown.enter.prevent="openTab(tab)"`: `@keydown.enter.prevent="openMenu(tab)"`,
			`@keydown.enter.prevent`:                `@keydown.ctrl.enter`,
			`.enter.prevent`:                        `.enter.shift`,
			`<a role="button"`:                      `<a v-for="tab in tab.children" role="button"`,
			`<a `:                                   `<a v-if="ready" `,
		}},
	}, func(source string) *template.MarkupDocument {
		return template.TemplateDocument("Tabs.vue", source, template.DialectVue, nil)
	})
}
