package corerules_test

import "testing"

func TestLabelInTheSameTemplate(t *testing.T) {
	const page = "/p/index.html"
	const label = `<label for="edge">Edge</label>`
	const input = `<input id="edge" placeholder="edge">`
	for _, example := range []struct {
		name, markup string
		reported     bool
	}{
		{"beside the field", `<template x-if="adding"><form>` + label + input + `</form></template>`, false},
		{"around a nested template", `<template x-if="adding"><form>` + label + `<template x-if="open">` + input + `</template></form></template>`, false},
		{"another id", `<template x-if="adding"><form><label for="node">Node</label>` + input + `</form></template>`, true},
		{"in another template", `<template x-if="adding">` + label + `</template><template x-if="open">` + input + `</template>`, true},
		{"in another nested template", `<template x-if="adding"><form><template x-if="closed">` + label + `</template><template x-if="open">` + input + `</template></form></template>`, true},
		{"inside a shadow root", `<template x-if="adding"><div><template shadowrootmode="open">` + label + `</template></div>` + input + `</template>`, true},
		{"outside the shadow root", `<template x-if="adding">` + label + `<div><template shadowrootmode="open">` + input + `</template></div></template>`, true},
	} {
		t.Run(example.name, func(t *testing.T) {
			// The page has a label elsewhere, so an unlabelled field counts as one.
			source := `<html lang="en"><body><label for="name">Name</label><input id="name">` + example.markup + `</body></html>`
			findings := projectFindings(map[string]string{page: source}, page, "a11y-missing-form-label")
			if reported := len(findings) > 0; reported != example.reported {
				t.Errorf("reported = %v, want %v", reported, example.reported)
			}
		})
	}
}
