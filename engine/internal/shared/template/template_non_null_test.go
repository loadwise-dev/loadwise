package template

import "testing"

// A non-null assertion before a division must not be read as the start of a regular expression, which swallowed the
// markup after the expression.
func TestNonNullAssertionBeforeDivision(t *testing.T) {
	for _, source := range []string{
		`<div title={a! / 2}><i></i></div><img>`,
		`<div style="width: {done![0] / total! * 100}%"><i></i></div><img>`,
		`<div>{#if a! / 2 > 1}<i></i>{/if}</div><img>`,
	} {
		elements := WalkElements(TemplateDocument("a.svelte", source, DialectSvelte, nil).Roots)
		if len(elements) != 3 || elements[2].TagName != "img" {
			t.Errorf("%s: %d elements", source, len(elements))
		}
	}
	for _, source := range []string{`{!/}/.test(a)}<img>`, `{a && !/}/.test(a)}<img>`, `{a != /}/.source}<img>`} {
		if elements := WalkElements(TemplateDocument("a.svelte", source, DialectSvelte, nil).Roots); len(elements) != 1 {
			t.Errorf("%s: %d elements", source, len(elements))
		}
	}
}
