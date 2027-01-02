package frontendfrontend2

import (
	"slices"
	"testing"
)

func TestAngularTemplateMemberCalls(t *testing.T) {
	const imports = `import { Component, ChangeDetectionStrategy } from '@angular/core';
	const optimistic = {changeDetection: ChangeDetectionStrategy.OnPush};
	const ordinary = {changeDetection: ChangeDetectionStrategy.Default};`
	for _, test := range []struct {
		name, options, body, want string
	}{
		{"array bracket", "", "return this.items['reduce']((sum, item) => sum + item, 0);", unproven},
		{"array dynamic", "", "return this.items[operation](fn);", noFinding},
		{"callback only", "", "return () => this.items.map(fn);", noFinding},
		{"member bracket", "", "return this['count']();", unproven},
		{"member parens", "", "return (this.count)();", unproven},
		{"method reference", "", "return this.count;", noFinding},
		{"unrelated member", "", "return other['count']();", noFinding},
		{"earlier OnPush", "changeDetection: ChangeDetectionStrategy.OnPush, ...ordinary,", "return this.count();", unproven},
		{"final OnPush", "...ordinary, ...optimistic,", "return this.count();", "contextual"},
		{"computed strategy", "['changeDetection']: (ChangeDetectionStrategy.OnPush),", "return this.count();", "contextual"},
	} {
		source := imports + "@Component({" + test.options + " template:'{{ total() }}'}) export class Panel { items: number[]=[]; total() {" + test.body + "} count() { for(const item of this.items) {} } }"
		got := findingState(t, "panel.component.ts", source, "angular-template-method-call")
		if test.want == "contextual" && got != noFinding && got != unproven && got != confirmed {
			continue
		}
		if got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}

func TestAngularCommentBoundaries(t *testing.T) {
	for _, sample := range []struct{ markup, want string }{
		{"a<!-- b\n", "a"},
		{`<div title='<!--'>{{ total() }}</div><!-- hidden -->`, `<div title='<!--'>{{ total() }}</div>`},
		{`{{ '<!--' }}<!-- hidden -->{{ '-->' }}`, `{{ '<!--' }}{{ '-->' }}`},
		{`@if (label === '<!--') { <!-- hidden --> }`, `@if (label === '<!--') {  }`},
		{`@let label = '<!--'; <!-- hidden -->{{ total() }}`, `@let label = '<!--'; {{ total() }}`},
	} {
		if got := withoutAngularComments(sample.markup); got != sample.want {
			t.Errorf("%s: got %q, want %q", sample.markup, got, sample.want)
		}
	}
}

func TestAngularTemplateLocalComments(t *testing.T) {
	for _, sample := range []struct{ markup, want string }{
		{"<!-- <input #total> -->{{ total() }}", unproven},
		{"<!-- @let total = fallback; -->{{ total() }}", unproven},
		{"@let total = fallback; {{ total() }}", noFinding},
		{`<span title="<!--"></span>@let total = fallback; <span title="-->"></span>{{ total() }}`, noFinding},
		{`<span title="<!--"></span>{{ total() }}`, unproven},
		{"<!-- {{ total() }} -->", noFinding},
	} {
		source := `import { Component } from "@angular/core";
			@Component({ template: '` + sample.markup + `' })
			export class Panel {
				items: number[] = [];
				fallback = () => 0;
				total() { return this.items.reduce((sum, item) => sum + item, 0); }
			}`
		if got := findingState(t, "panel.component.ts", source, "angular-template-method-call"); got != sample.want {
			t.Errorf("%s: got %q, want %q", sample.markup, got, sample.want)
		}
	}
}

func TestAngularLoopingOrder(t *testing.T) {
	file := parse(t, `class X {
		a(){this.c()}
		b(){this.a()}
		c(){this.d()}
		d(){for(;;){}}
		e(){this.f()}
		f(){this.e()}
		g(){this.d()}
		h(){this.g()}
		i(){this.h()}
	}`)
	got := loopingMembers(file.Statements.Nodes[0], nil).Keys()
	want := []string{"d", "c", "g", "h", "i", "a", "b"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
