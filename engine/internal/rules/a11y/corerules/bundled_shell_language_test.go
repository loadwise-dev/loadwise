package corerules_test

import "testing"

func TestBundledShellLanguage(t *testing.T) {
	const page = "/app/public/index.html"
	const html = `<!DOCTYPE html><html><head><title>App</title></head><body><div id="app"><img src="./spin.svg" alt="loading"></div></body></html>`
	for name, tc := range map[string]struct {
		files      map[string]string
		contextual bool
	}{
		"entry graph sets lang on html element": {
			files: map[string]string{
				"/app/package.json": `{"dependencies":{"vue":"2.6.11"}}`,
				"/app/src/main.js":  `import Vue from 'vue'; import App from './App'; new Vue({ render: h => h(App) }).$mount('#app');`,
				"/app/src/App.vue":  `<template><div id="app"></div></template><script>export default { created() { document.querySelector('html').setAttribute('lang', 'en'); } }</script>`,
				page:                html,
			},
			contextual: true,
		},
		"entry graph does not set lang stays visible": {
			files: map[string]string{
				"/app/package.json": `{"dependencies":{"vue":"2.6.11"}}`,
				"/app/src/main.js":  `import Vue from 'vue'; import App from './App'; new Vue({ render: h => h(App) }).$mount('#app');`,
				"/app/src/App.vue":  `<template><div id="app"></div></template><script>export default { created() { console.log('ready'); } }</script>`,
				page:                html,
			},
			contextual: false,
		},
		"non-main page stays visible": {
			files: map[string]string{
				"/app/package.json":      `{"dependencies":{"vue":"2.6.11"}}`,
				"/app/src/main.js":       `import App from './App';`,
				"/app/src/App.vue":       `<script>document.querySelector('html').setAttribute('lang', 'en');</script>`,
				"/app/public/other.html": html,
			},
			contextual: false,
		},
	} {
		target := page
		if name == "non-main page stays visible" {
			target = "/app/public/other.html"
		}
		t.Run(name, func(t *testing.T) {
			expectContext(t, tc.files, target, "a11y-html-missing-lang", tc.contextual)
		})
	}
}
