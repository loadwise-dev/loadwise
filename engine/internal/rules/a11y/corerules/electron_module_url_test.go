package corerules_test

import "testing"

func TestElectronModuleURLViewport(t *testing.T) {
	const page = "/app/src/electron/window/main/index.html"
	const html = `<html><head><meta name="viewport" content="initial-scale=1, maximum-scale=1, user-scalable=no"></head><body></body></html>`
	for name, tc := range map[string]struct {
		files      map[string]string
		contextual bool
	}{
		"loaded via cross-module file URL": {
			files: map[string]string{
				"/app/package.json":                     `{"main":"src/app.mjs","devDependencies":{"electron":"30.0.0"}}`,
				"/app/src/electron/global.mjs":          `export const state = { indexHtml: 'file://' + import.meta.dirname + '/window/main/index.html' };`,
				"/app/src/electron/window/main/win.mjs": `win.loadURL(state.indexHtml + '?port=1234');`,
				page:                                    html,
			},
			contextual: true,
		},
		"web build script stays visible": {
			files: map[string]string{
				"/app/package.json":                     `{"main":"src/app.mjs","scripts":{"build:web":"vite build"},"devDependencies":{"electron":"30.0.0"}}`,
				"/app/src/electron/global.mjs":          `export const state = { indexHtml: 'file://' + import.meta.dirname + '/window/main/index.html' };`,
				"/app/src/electron/window/main/win.mjs": `win.loadURL(state.indexHtml);`,
				page:                                    html,
			},
			contextual: false,
		},
		"unreferenced page stays visible": {
			files: map[string]string{
				"/app/package.json":                     `{"main":"src/app.mjs","devDependencies":{"electron":"30.0.0"}}`,
				"/app/src/electron/global.mjs":          `export const state = { otherHtml: 'file://' + import.meta.dirname + '/window/other/index.html' };`,
				"/app/src/electron/window/main/win.mjs": `win.loadURL(state.otherHtml);`,
				page:                                    html,
			},
			contextual: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, tc.files, page, "a11y-viewport-zoom-disabled", tc.contextual)
		})
	}
}
