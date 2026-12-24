package corerules_test

import "testing"

// A submit handler that does nothing still lets the browser post the form.
func TestTypelessButtonWhenTheFormIsNotCancelled(t *testing.T) {
	const page, vue, angular, react = "/app/public/index.html", "/app/src/Edit.vue", "/app/src/edit.component.html", "/app/src/edit.tsx"
	inline := func(submit string) string {
		return `<html lang="en"><body><form action="/orders" method="post" onsubmit="` + submit + `"><button onclick="pick()">Pick</button></form></body></html>`
	}
	inVue := func(form, script string) string {
		return `<template>` + form + `<button @click="pick">Pick</button></form></template><script setup>` + script + `</script>`
	}
	checkEvidence(t, "a11y-button-missing-type", []evidenceExample{
		{"inline stops propagation", page, inline("event.stopPropagation()"), false},
		{"inline bare return", page, inline("return"), false},
		{"inline names a function without calling it", page, `<html lang="en"><body><form onsubmit="stay"><button onclick="pick()">Pick</button></form><script>function stay(event) { event.preventDefault(); }</script></body></html>`, false},
		{"inline return false", page, inline("return false"), true},
		{"inline preventDefault", page, inline("event.stopPropagation(); event.preventDefault();"), true},
		{"vue empty function", vue, inVue(`<form @submit="noop">`, `const noop = () => {}`), false},
		{"vue return false", vue, inVue(`<form @submit="stay">`, `const stay = () => { return false }`), false},
		{"vue empty function with modifier", vue, inVue(`<form @submit.prevent="noop">`, `const noop = () => {}`), true},
		{"vue bare modifier", vue, inVue(`<form @submit.prevent>`, ``), true},
		{"vue cancelling function", vue, inVue(`<form @submit="stay">`, `const stay = (event) => { event.preventDefault() }`), true},
		{"react return false", react, component(`<form onSubmit={() => { return false; }}><button onClick={pick}>Pick</button></form>`), false},
		{"react undefined", react, component(`<form onSubmit={() => undefined}><button onClick={pick}>Pick</button></form>`), false},
		{"angular ngSubmit", angular, `<form (ngSubmit)="$event.stopPropagation(); return"><button (click)="pick()">Pick</button></form>`, true},
	})
}
