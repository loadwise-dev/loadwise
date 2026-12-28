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

func jsxVerdict(source string) string {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/card.tsx", Path: "/r/card.tsx"},
		"export const Card = () => "+source+";", core.ScriptKindTSX)
	return clickableVerdict(a11ycore.JSXDocument(file, "card.tsx"))
}

func TestAControlThatMakesTheSameCallIsAKeyboardPath(t *testing.T) {
	for source, want := range map[string]string{
		`<div onClick={upload}><Empty actions={<Button onClick={(e) => { e.stopPropagation(); upload() }}>Add</Button>} /></div>`:                                        "contextual",
		`<section><div onClick={hide} /><aside><IconButton onPress={hide} /></aside></section>`:                                                                          "contextual",
		`<li><div onClick={() => edit(person)}>{person.name}</div><button onClick={() => edit(person)}>Edit</button></li>`:                                               "contextual",
		`<li><img onClick={start.bind(null, app)} alt="" /><button onClick={start.bind(null, app)}>Start</button></li>`:                                                  "contextual",
		`<div><ul>{recent.map((item) => <div onClick={() => open(item)}>x</div>)}</ul><ul>{all.map((item) => <button onClick={() => open(item)}>x</button>)}</ul></div>`: "shown",
		`<li><div onClick={() => edit(person)}>x</div><button onClick={() => edit(other)}>Edit</button></li>`:                                                            "shown",
		`<li><div onClick={upload}>x</div><button onClick={remove}>Remove</button></li>`:                                                                                 "shown",
		`<li><div onClick={upload}>x</div><span onClick={upload}>y</span></li>`:                                                                                          "shown",
		`<li><div onClick={upload}>x</div>{ready && <button onClick={upload}>Add</button>}</li>`:                                                                         "shown",
		`<li><div onClick={upload}>x</div><button disabled onClick={upload}>Add</button></li>`:                                                                           "shown",
		`<li><div onClick={(e) => pick(e.target)}>x</div><button onClick={(e) => pick(e.target)}>Pick</button></li>`:                                                     "shown",
		`<div onClick={() => setOpen(!open)}><button onClick={() => setOpen(!open)}>More</button></div>`:                                                                 "contextual",
		`<div onClick={() => flip(!open)}><Button onPress={() => { flip(!open) }}>More</Button></div>`:                                                                   "shown",
		`<li><div onClick={() => { save(); close() }}>x</div><button onClick={close}>Close</button></li>`:                                                                "shown",
		`<main><div onClick={() => setSelected(null)}><Canvas><Block /></Canvas></div></main>`:                                                                           "contextual",
		`<main><div onClick={() => setSelected(null)}><CrossIcon /></div></main>`:                                                                                        "shown",
		`<main><div onClick={() => setSelected(row)}><Canvas><Block /></Canvas></div></main>`:                                                                            "shown",
		`<div onClick={() => field.current.click()}><input ref={field} type="checkbox" disabled={busy} /></div>`:                                                         "contextual",
		`<div><div onClick={back}>Back</div><DrawerTrigger><button onClick={back}>Filters</button></DrawerTrigger></div>`:                                                "shown",
		`<li><div onClick={upload}>x</div><Menu.Item onClick={upload}>Add</Menu.Item></li>`:                                                                              "contextual",
		`<div onClick={() => field.current.click()}><input ref={field} type="file" /></div>`:                                                                             "shown",
		`<div onClick={() => field.current.click()}><input ref={other} type="checkbox" /></div>`:                                                                         "shown",
	} {
		if got := jsxVerdict(source); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}

func TestTemplateControlsCompareByCall(t *testing.T) {
	for source, want := range map[string]string{
		`<div @click="$emit('leave')"></div><div role="dialog"><button @click="$emit('leave')">x</button></div>`:                              "contextual",
		`<div @click="leave"></div><div><button @click="leave()">x</button></div>`:                                                            "contextual",
		`<div @click="leave"></div><div><button v-if="ready" @click="leave">x</button></div>`:                                                 "shown",
		`<div v-for="item in recent" @click="open(item)">x</div><ul><li v-for="item in all"><button @click="open(item)">x</button></li></ul>`: "shown",
		`<div @click="leave"></div><div><button @click="stay">x</button></div>`:                                                               "shown",
	} {
		document := template.TemplateDocument("card.vue", "<template>"+source+"</template>", template.DialectVue, nil)
		if got := clickableVerdict(document); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}

func TestSameCallInAnotherLoopIsAnotherAction(t *testing.T) {
	for source, want := range map[string]string{
		`<div><p v-for="(item, index) in recent" @click="open(item)">x</p><button @click="open(item)">x</button></div>`: "shown",
		`<ul><li v-for="item in all"><p @click="open(item)">x</p><button @click="open(item)">x</button></li></ul>`:      "contextual",
		`<div><p @click="reload()">x</p><span v-for="item in all"><button @click="reload()">x</button></span></div>`:    "contextual",
	} {
		document := template.TemplateDocument("list.vue", "<template>"+source+"</template>", template.DialectVue, nil)
		if got := clickableVerdict(document); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
	const angular = `<div><p *ngFor="let item of recent" (click)="open(item)">x</p><span *ngFor="let item of all"><button (click)="open(item)">x</button></span></div>`
	if got := clickableVerdict(template.TemplateDocument("list.component.html", angular, template.DialectAngular, nil)); got != "shown" {
		t.Errorf("%s: %s, want shown", angular, got)
	}
	const svelte = `<div>{#each recent as item}<p on:click={() => open(item)}>x</p>{/each}{#each all as item}<button on:click={() => open(item)}>x</button>{/each}</div>`
	if got := clickableVerdict(template.TemplateDocument("List.svelte", svelte, template.DialectSvelte, nil)); got != "shown" {
		t.Errorf("%s: %s, want shown", svelte, got)
	}
}

func TestASubmitThatCannotHappenIsNotShown(t *testing.T) {
	const script = `<script>
function send(done) {
  post(done)
  event.preventDefault()
}
function maybe() {
  if (skip) return
  event.preventDefault()
}
function log() { record() }
</script>
`
	for source, want := range map[string]string{
		`<form><button onclick="send();">Save</button></form>`:                            "contextual",
		`<form><button onclick="maybe()">Save</button></form>`:                            "shown",
		`<form><button onclick="log()">Save</button></form>`:                              "shown",
		`<form><button onclick="go()" disabled="{{ busy || true }}">Next</button></form>`: "shown",
	} {
		if got := verdictFor("a11y-button-missing-type", template.TemplateDocument("/r/form.html", script+source, template.DialectHTML, nil)); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
	for source, want := range map[string]string{
		`<form><button (click)="next()" [disabled]="page > 1 || true">Next</button></form>`: "none",
		`<form><button (click)="next()" [disabled]="busy">Next</button></form>`:             "shown",
	} {
		if got := verdictFor("a11y-button-missing-type", template.TemplateDocument("/r/pages.component.html", source, template.DialectAngular, nil)); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
	for source, want := range map[string]string{
		`<div role="text"><em>not</em> x</div>`:   "contextual",
		`<div role="text">x</div>`:                "shown",
		`<div role="header"><em>not</em> x</div>`: "shown",
	} {
		if got := verdictFor("a11y-invalid-aria", template.TemplateDocument("/r/a.html", source, template.DialectHTML, nil)); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}

func verdictFor(rule string, document *template.MarkupDocument) string {
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() == rule {
			if finding.String("contextualReason") != "" {
				return "contextual"
			}
			return "shown"
		}
	}
	return "none"
}
