package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestGuardedBackdropWithCloseButton(t *testing.T) {
	const button = `<button onClick={() => dismiss()}><Icon /></button>`
	const source = `function Drawer() {
  const onBackdrop = (event: React.SyntheticEvent) => {
    event.stopPropagation();
    event.nativeEvent.stopImmediatePropagation();
    if (event.target === event.currentTarget) { dismiss(); }
  };
  return <div className="fixed top-0 left-0 w-full h-screen" onClick={onBackdrop}>
    <div><header>` + button + `</header></div>
  </div>
}`
	for from, to := range map[string]string{
		"":                    "",
		"() => dismiss()":     "() => cancel()",
		"dismiss();":          "save(); dismiss();",
		"event.currentTarget": "other.currentTarget",
		"event.nativeEvent":   "other.nativeEvent",
		"event.target ===":    "event.target !==",
		"fixed":               "relative",
		"<button ":            "<button disabled ",
		"<button onClick":     "<button tabIndex={-1} onClick",
		"<header>":            "<header hidden>",
		"() => dismiss()}":    "() => dismiss(item)}",
		button:                "{enabled && " + button + "}",
		"function Drawer()":   "function Elsewhere() { const onBackdrop = save }\nfunction Drawer()",
	} {
		markup := strings.Replace(source, from, to, 1)
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/panel.tsx", Path: "/r/panel.tsx"}, markup, core.ScriptKindTSX)
		assertClickContext(t, a11ycore.JSXDocument(file, "panel.tsx"), from == "")
	}
}

func TestEscapeActivatesOverlayAction(t *testing.T) {
	const source = `function Panel() {
  function onKey(event: KeyboardEvent) {
    switch (event.key) {
      case 'Enter':
        confirm()
        break
      case 'Escape':
        event.preventDefault()
        dismiss()
        break
    }
  }
  document.addEventListener('keydown', onKey)
  return <div className="fixed inset-0">
    <div className="absolute inset-0" onClick={dismiss} />
  </div>
}`
	for from, to := range map[string]string{
		"":                  "",
		"dismiss()":         "hideSomethingElse()",
		"'Escape'":          "'Tab'",
		"event.key":         "other.key",
		"keydown":           "scroll",
		"{dismiss}":         "{confirm}",
		"onClick={dismiss}": "onClick={() => { save(); dismiss() }}",
		"fixed inset-0":     "relative",
		"absolute inset-0":  "absolute",
		"/>":                ">Contents</div>",
	} {
		markup := strings.Replace(source, from, to, 1)
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/panel.tsx", Path: "/r/panel.tsx"}, markup, core.ScriptKindTSX)
		assertClickContext(t, a11ycore.JSXDocument(file, "panel.tsx"), from == "")
	}
}

func assertClickContext(t *testing.T, document *template.MarkupDocument, contextual bool) {
	t.Helper()
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() != "a11y-clickable-non-interactive" {
			continue
		}
		if _, found := finding.Get("contextualReason"); found != contextual {
			t.Errorf("%s: contextual=%v, want %v", document.Text, found, contextual)
		}
		return
	}
	t.Errorf("missing clickable finding for %s", document.Text)
}

func TestRowWithMatchingKeyboardAction(t *testing.T) {
	const child = `<div className="label"
      role={item.enabled ? "button" : undefined}
      tabIndex={item.enabled ? 0 : undefined}
      onKeyDown={
        item.enabled
          ? (event) => {
              if (event.target === event.currentTarget &&
                  (event.key === "Enter" || event.key === " ")) {
                event.preventDefault();
                void activate();
              }
            }
          : undefined
      }
    >{item.name}</div>`
	const source = `export const View = () =>
  <div onClick={item.enabled ? () => void activate() : undefined}>` + child + `</div>`
	for from, to := range map[string]string{
		"":                        "",
		"item.enabled ? ()":       "item.visible ? ()",
		"() => void activate()":   "() => { save(); activate() }",
		"activate() : undefined":  "activate() : cancel",
		"role={item.enabled":      "role={other.enabled",
		`"button"`:                `"note"`,
		"? 0 :":                   "? -1 :",
		"tabIndex={item.enabled":  "tabIndex={other.enabled",
		`" "`:                     `"Tab"`,
		"event.key ===":           "other.key ===",
		"void activate();":        "void cancel();",
		"item.enabled\n":          "item.visible\n",
		child:                     "{ok && " + child + "}",
		"(event)":                 "(activate)",
		"event.preventDefault();": "event.preventDefault(); save();",
		"className":               "hidden className",
		`"label"`:                 `"invisible"`,
		"className=":              "{...options} className=",
		`className="label"`:       `className={hidden ? "invisible" : ""}`,
		`role={item.enabled ? "button" : undefined}`: `role="item.enabled ? 'button' : undefined"`,
		"tabIndex={item.enabled ? 0 : undefined}":    `tabIndex="item.enabled ? 0 : undefined"`,
	} {
		markup := strings.ReplaceAll(source, from, to)
		if from != "" && markup == source {
			t.Fatalf("missing test substitution %q", from)
		}
		if from == "(event)" {
			markup = strings.ReplaceAll(markup, "event.", "activate.")
		}
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"}, markup, core.ScriptKindTSX)
		assertClickContext(t, a11ycore.JSXDocument(file, "row.tsx"), from == "")
	}
}

func TestAngularSiblingToggle(t *testing.T) {
	const action = `(click)="row.expanded = !row.expanded"`
	const trigger = `@if (row.image) { <img alt="Cover" ` + action + ` /> }`
	const button = `<p-button ` + action + ` [icon]="row.expanded ? 'up' : 'down'"></p-button>`
	for control, contextual := range map[string]bool{
		"<section>" + button + "</section>":                                    true,
		"<template><section>" + button + "</section></template>":               false,
		`<button type="button" ` + action + `>Toggle</button>`:                 true,
		`<button (click)="other.expanded = !other.expanded">Toggle</button>`:   false,
		`<p-button (click)="row.expanded = !row.expanded; save()"></p-button>`: false,
		"@if (canEdit) {" + button + "}":                                       false,
		"@for (other of more; track other) {" + button + "}":                   false,
		`<p-button [disabled]="busy" ` + action + `></p-button>`:               false,
		`<section hidden>` + button + `</section>`:                             false,
		`<section *ngIf="enabled">` + button + `</section>`:                    false,
		`<section class="hidden">` + button + `</section>`:                     false,
		`<div ` + action + `>Other div</div>`:                                  false,
		`</div><div>` + button:                                                 false,
	} {
		markup := "@for (row of rows; track row) {<div>" + trigger + control + "</div>}"
		assertClickContext(t, template.TemplateDocument("list.component.html", markup, template.DialectAngular, nil), contextual)
	}
}

func TestVueEquivalentDismissals(t *testing.T) {
	const layer = `class="absolute top-0 bottom-0 left-0 right-0" @click.prevent="$emit('close')"`
	const backdrop = `<div ` + layer + ` />`
	const link = `<a href="#" @click.prevent="$emit('close')">Dismiss</a>`
	const sizedPanel = `<section :style="wide ? null : { maxWidth: '900px' }">`
	for markup, contextual := range map[string]bool{
		backdrop + `<a tabindex="0" @click.prevent="$emit('close')">Dismiss</a>`:                             false,
		backdrop + `<div class="hidden">` + link + `</div>`:                                                  false,
		backdrop + `<form><button @click="$emit('close')">Submit</button></form>`:                            false,
		backdrop + `<div inert>` + link + `</div>`:                                                           false,
		backdrop + `<section><div :inert="off">` + link + `</div></section>`:                                 false,
		backdrop + `<details>` + link + `</details>`:                                                         false,
		backdrop + `<details :open="expanded">` + link + `</details>`:                                        false,
		backdrop + `<details open>` + link + `</details>`:                                                    true,
		backdrop + `<template>` + link + `</template>`:                                                       false,
		backdrop + `<template><section>` + link + `</section></template>`:                                    false,
		backdrop + `<template></template><section>` + link + `</section>`:                                    true,
		backdrop + `<section :class="{'overflow-hidden': busy}">` + link + `</section>`:                      true,
		backdrop + `<section class="toolbar" :class="{hidden: busy}">` + link + `</section>`:                 false,
		backdrop + `<button :class="busy ? 'invisible' : ''" @click="$emit('close')">Dismiss</button>`:       false,
		backdrop + "<section><header>" + link + "</header></section>":                                        true,
		`<div v-if="!wide" ` + layer + ` />` + sizedPanel + `<div v-if="!wide">` + link + `</div></section>`: true,
		`<div v-if="!wide" ` + layer + ` />` + sizedPanel + `<div v-if="wide">` + link + `</div></section>`:  false,
		backdrop + `<button @click="$emit('close')">Dismiss</button>`:                                        true,
		backdrop + `<button disabled @click="$emit('close')">Dismiss</button>`:                               false,
		backdrop + `<button @click="$emit('save')">Save</button>`:                                            false,
		backdrop + `<button @click.ctrl="$emit('close')">Close</button>`:                                     false,
		backdrop + `<span hidden>` + link + `</span>`:                                                        false,
		backdrop + `<div :style="computedStyle">` + link + `</div>`:                                          false,
		backdrop + `<a tabindex="-1" href="#" @click.prevent="$emit('close')">Dismiss</a>`:                   false,
		`<div ` + layer + `>Click</div>` + link:                                                              false,
		backdrop + `<div @click="$emit('close')">Dismiss</div>`:                                              false,
	} {
		document := template.TemplateDocument("dialog.vue", "<template><div>"+markup+"</div></template>", template.DialectVue, nil)
		assertClickContext(t, document, contextual)
	}
}

func TestRowButtonForwardsClassAction(t *testing.T) {
	const source = `class Row extends Component {
  open = () => this.setState({visible: true});
  activate = event => {
    event.stopPropagation();
    this.open();
  };
  render() {
    return <Fragment>
      <tr onClick={this.open}>
        <td>Details</td>
        <td><div className={styles.controls}>
          <button type="button" onClick={this.activate}>Show</button>
        </div></td>
      </tr>
    </Fragment>;
  }
}`
	for _, example := range []struct {
		from, to   string
		contextual bool
	}{
		{"", "", true},
		{">Show</button>", ` aria-label={label}><i /></button>`, true},
		{"this.open();", "this.remove();", false},
		{"event.stopPropagation();", "", false},
		{"event.stopPropagation();", "other.stopPropagation();", false},
		{"this.open();", "this.open(); this.remove();", false},
		{"open = ()", "open = (event)", false},
		{"this.activate}", "this.remove}", false},
		{"<button ", "<button disabled ", false},
		{"<button ", "<button tabIndex={-1} ", false},
		{"<td><div", "<td hidden><div", false},
		{"<button ", "<button {...props} ", false},
		{"activate = event", "unused = event", false},
		{"render() {", "render() { this.activate = other;", false},
		{`<button type="button" onClick={this.activate}>Show</button>`, `{ready && <button type="button" onClick={this.activate}>Show</button>}`, false},
	} {
		markup := strings.Replace(source, example.from, example.to, 1)
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"}, markup, core.ScriptKindTSX)
		assertClickContext(t, a11ycore.JSXDocument(file, "row.tsx"), example.contextual)
	}
}

func TestEquivalentKeyboardActions(t *testing.T) {
	const row = `<div onClick={event => {
   if ((event.target as HTMLElement).closest('a, button')) return;
   toggle(value => !value);
 }}>`
	const button = `<button type="button" onClick={() => toggle(prev => !prev)}>Toggle</button>`
	const focus = `<div role="button" tabIndex={0} `
	for markup, contextual := range map[string]bool{
		`<div onClick={() => router.push( items[i].url , options )}><a href={items[i].url}>Go</a></div>`:            true,
		`<div onClick={() => router.push(items[i].urlExtra)}><a href={items[i].url}>Go</a></div>`:                   false,
		`<div onClick={() => repush(items[i].url)}><a href={items[i].url}>Go</a></div>`:                             false,
		"<form>" + row + button + "</div></form>":                                                                   true,
		"<form>" + row + strings.Replace(button, `type="button"`, "", 1) + "</div></form>":                          false,
		row + strings.Replace(button, `type="button"`, `type="reset" form="other"`, 1) + "</div>":                   false,
		row + strings.Replace(button, `type="button"`, `type="submit" form="other"`, 1) + "</div>":                  false,
		row + `<span className="hidden">` + button + "</span></div>":                                                false,
		row + strings.Replace(button, `type="button"`, `className="invisible"`, 1) + "</div>":                       false,
		`<div onClick={e => {if(e.target.closest("button")) return; toggle(v => !v)}}>` + button + "</div>":         true,
		`<div onClick={e => {if(other.target.closest("button")) return; toggle(v => !v)}}>` + button + "</div>":     false,
		row + "<div {...props}>" + button + "</div></div>":                                                          false,
		row + `<button tabIndex={-1} onClick={() => toggle(v => !v)}>Toggle</button></div>`:                         false,
		`<div role="button" tabIndex onClick={e => e.currentTarget.focus()}>Menu</div>`:                             false,
		row + "<span>" + button + "</span></div>":                                                                   true,
		row + `<button onClick={() => other(prev => !prev)}>Other</button></div>`:                                   false,
		row + `<button onClick={() => toggle(prev => !other)}>Other</button></div>`:                                 false,
		row + `<button disabled onClick={() => toggle(prev => !prev)}>Disabled</button></div>`:                      false,
		row + `<fieldset disabled>` + button + "</fieldset></div>":                                                  false,
		row + `<span hidden>` + button + "</span></div>":                                                            false,
		row + "<details>" + button + "</details></div>":                                                             false,
		row + "<template>" + button + "</template></div>":                                                           false,
		row + "<section inert>" + button + "</section></div>":                                                       false,
		row + `{ready && ` + button + "}</div>":                                                                     false,
		`<div onClick={e => {if(e.target.closest("button")) return; save(); toggle(v => !v)}}>` + button + "</div>": false,
		focus + `onClick={(event) => event.currentTarget.focus()}>Menu</div>`:                                       true,
		focus + `onClick={e => other.currentTarget.focus()}>Menu</div>`:                                             false,
		focus + `onClick={e => e.target.focus()}>Menu</div>`:                                                        false,
		focus + `onClick={e => {e.currentTarget.focus(); open()}}>Menu</div>`:                                       false,
		`<div role="button" onClick={e => e.currentTarget.focus()}>Menu</div>`:                                      false,
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/view.tsx", Path: "/r/view.tsx"}, "export const View = () => "+markup, core.ScriptKindTSX)
		document := a11ycore.JSXDocument(file, "view.tsx")
		assertClickContext(t, document, contextual)
	}
}
