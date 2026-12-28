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
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// focusSample is a page whose click only moves focus, and the changes to it that must stay visible.
type focusSample struct {
	name, source string
	nearMisses   map[string]string
}

func checkFocusSamples(t *testing.T, samples []focusSample, read func(source string) *template.MarkupDocument) {
	t.Helper()
	for _, sample := range samples {
		t.Run(sample.name, func(t *testing.T) {
			assertClickContext(t, read(sample.source), true)
			for from, to := range sample.nearMisses {
				if !strings.Contains(sample.source, from) {
					t.Fatalf("the sample does not contain %q", from)
				}
				assertClickContext(t, read(strings.Replace(sample.source, from, to, 1)), false)
			}
		})
	}
}

func TestFocusOnlyClicksInScripts(t *testing.T) {
	checkFocusSamples(t, []focusSample{
		{"guarded callback", `function Composer({ readOnly, composer }) {
  const { fieldRef } = composer
  const handleSurface = useCallback(
    (event: React.MouseEvent<HTMLDivElement>) => {
      if (readOnly) return
      if (event.target === fieldRef.current) return
      if ((event.target as HTMLElement).closest('button')) return
      fieldRef.current?.focus()
    },
    [readOnly, fieldRef]
  )
  const label = useMemo(() => describe(composer), [composer])
  return <div onClick={handleSurface}><p>{label}</p><GrowingTextarea inputRef={fieldRef} /></div>
}`, map[string]string{
			"if (readOnly) return":                      "if (readOnly) { openHelp(); return }",
			"fieldRef.current?.focus()":                 "fieldRef.current?.focus(); submit()",
			"fieldRef.current?.focus()\n":               "focusRow(fieldRef.current)\n",
			"<GrowingTextarea ":                         "<GrowingTextarea tabIndex={-1} ",
			"function Composer(":                        "const GrowingTextarea = ({ inputRef }) => <textarea tabIndex={-1} ref={inputRef} />\nfunction Composer(",
			"const handleSurface =":                     "let handleSurface =",
			"<GrowingTextarea inputRef":                 "<GrowingTextarea {...composer.field} inputRef",
			"GrowingTextarea":                           "GrowingPanel",
			"inputRef={fieldRef}":                       "inputRef={otherRef}",
			"closest('button')) return\n":               "closest('button')) composer.draft = ''\n",
			"function Composer({ readOnly, composer })": "function Other({ fieldRef }) { return fieldRef }\nfunction Composer({ readOnly, composer })",
		}},
		{"method and code editor", `import Monaco, { loader } from 'react-monaco-editor';
class Note extends Component {
  focusBody = () => this.editor?.focus();
  ready = (editor, monaco) => { this.editor = editor; monaco.start(); };
  render() {
    return <div onClick={(event: React.MouseEvent) => {
      // The editor places the caret itself.
      const target = event.target as HTMLDivElement;
      if (target.classList.contains('view-line')) { return; }
      this.focusBody();
    }}><Monaco editorDidMount={this.ready} options={{ readOnly: false }} /></div>;
  }
}`, map[string]string{
			"'react-monaco-editor'":         "'./monaco'",
			"this.editor = editor;":         "this.other = editor;",
			"() => this.editor?.focus()":    "() => { this.editor?.focus(); this.setState({ open: true }); }",
			"options={{ readOnly: false }}": "options={{ tabIndex: readOnly ? -1 : 0 }}",
			"class Note ":                   "class Panel extends Component {}\nclass Note ",
			"this.focusBody();\n":           "this.focusBody(); this.props.onOpen();\n",
			"{ return; }":                   "{ this.props.onLine(target); return; }",
		}},
		{"rich text editor", `import { EditorContent } from '@tiptap/react';
function Mail() {
  const editor = useMailEditor();
  return <div onClick={() => { editor.commands.focus('end'); }}><Toolbar editor={editor} /><EditorContent editor={editor} /></div>;
}`, map[string]string{
			"editor.commands.focus('end')":   "editor.chain().focus().toggleBold().run()",
			"editor.commands.focus":          "editor.commands.insertContent",
			"<EditorContent editor={editor}": "<EditorContent editor={preview}",
			"'@tiptap/react'":                "'./editor'",
		}},
		{"rich text editor chain", `import { EditorContent } from '@tiptap/react';
const Mail = ({ editor }) =>
  <div onClick={() => editor?.chain().focus().run()}><EditorContent editor={editor} /></div>;`, map[string]string{
			".focus().run()":  ".focus().insertContent('@').run()",
			".focus().run()}": ".run()}",
		}},
		{"draft editor assigned by a callback", `import { Editor } from 'draft-js';
class Message extends Component {
  focus() { this.area?.focus(); }
  render() { return <div onClick={this.focus}><Editor ref={node => (this.area = node)} /></div>; }
}`, map[string]string{
			"this.area = node":    "this.wrapper = node",
			"'draft-js'":          "'./draft'",
			"<Editor ":            "<Editor tabIndex={-1} ",
			"this.area?.focus();": "this.area?.focus(); this.props.onFocus();",
		}},
		{"element id", `function Picker({ off }) {
  const inputId = useId();
  return <div onClick={() => document.getElementById(inputId)?.focus()}>
    <span>Ann</span><input id={inputId} disabled={off} role="combobox" />
  </div>;
}`, map[string]string{
			"id={inputId}":                     "id={otherId}",
			"disabled={off}":                   "disabled",
			"<input ":                          "<input tabIndex={-1} ",
			"disabled={off} ":                  "tabIndex={off ? -1 : 0} ",
			"getElementById(inputId)?.focus()": "getElementById(inputId)?.click()",
		}},
		{"input beside the wrapper", `function Field({ prefix }) {
  const localRef = useRef<HTMLInputElement>(null);
  const mergedRef = useMergeRefs([outerRef, localRef]);
  return <div>
    <span onClick={() => localRef.current?.focus()}>{prefix}</span>
    <HeadlessInput ref={mergedRef} />
  </div>;
}`, map[string]string{
			"<HeadlessInput":             "<RovingItem",
			"[outerRef, localRef]":       "[outerRef, otherRef]",
			"ref={mergedRef}":            "ref={mergedRef} {...rest}",
			"localRef.current?.focus()}": "{ localRef.current?.focus(); setOpen(true); }}",
		}},
		{"constant for the field", `class Console extends Component {
  onSurface = () => {
    const input = this.input;
    if (!input || !this.props.running) { return; }
    if (input !== document.activeElement) input.focus({ preventScroll: true });
  };
  render() {
    return <div onClick={this.onSurface}><input style={{ color: this.props.color }} ref={node => { this.input = node; }} /></div>;
  }
}`, map[string]string{
			"const input = this.input": "const input = this.createInput()",
			"input.focus(":             "focusSession(",
			"{ return; }":              "{ this.count++; return; }",
			"<input ":                  "<div ",
		}},
	}, func(source string) *template.MarkupDocument {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/panel.tsx", Path: "/r/panel.tsx"}, source, core.ScriptKindTSX)
		return a11ycore.JSXDocument(file, "panel.tsx")
	})
}

func TestFocusOnlyClicksInVueTemplates(t *testing.T) {
	checkFocusSamples(t, []focusSample{
		{"setup function", `<template><div>
  <div class="label" @click="focus"><slot name="label" /></div>
  <div ref="container" tabindex="0" @keydown.space="show">{{ text }}</div>
</div></template>
<script setup lang="ts">
const container = ref<HTMLElement | null>(null);
const focus = () => container.value?.focus();
</script>`, map[string]string{
			`tabindex="0"`:                `tabindex="-1"`,
			`ref="container"`:             `ref="other"`,
			"container.value?.focus()":    "focusSession(container.value)",
			"=> container.value?.focus()": "=> { container.value?.focus(); open.value = true; }",
		}},
		{"component method", `<template>
  <div @click="enter"><span>{{ text }}</span><textarea ref="editor"></textarea></div>
</template>
<script>
export default { methods: {
  enter() {
    if (this.disabled) { return; }
    this.$refs.editor?.focus();
  }
} };
</script>`, map[string]string{
			"<textarea ":  `<textarea tabindex="-1" `,
			"{ return; }": "{ this.warn(); return; }",
			"methods:":    "computed:",
		}},
	}, func(source string) *template.MarkupDocument {
		return template.TemplateDocument("field.vue", source, template.DialectVue, nil)
	})
}

func TestFocusOnlyClicksInAngularTemplates(t *testing.T) {
	const file, script = "/app/body.component.html", `
@Component({ templateUrl: './body.component.html' })
export class BodyComponent {
  @ViewChild('area') field: ElementRef<HTMLTextAreaElement>;
  resize() { const area = this.field.nativeElement; area.style.height = '0'; }
  select() { const area = this.field.nativeElement; area.select(); }
  onSurface(event: MouseEvent): void {
    if (event.target === event.currentTarget || (event.target as HTMLElement).closest('.lines')) {
      this.field?.nativeElement.focus();
    }
  }
}`
	for change, contextual := range map[[2]string]bool{
		{"", ""}: true,
		{"nativeElement.focus();", "nativeElement.focus(); this.save();"}: false,
		{"ViewChild('area')", "ViewChild('other')"}:                       false,
	} {
		files := vfstest.FromMap(map[string]string{file: "", "/app/body.component.ts": strings.Replace(script, change[0], change[1], 1)}, true)
		document := template.TemplateDocument(file, `<div (click)="onSurface($event)"><pre></pre><textarea #area></textarea></div>`, template.DialectAngular, nil)
		for _, finding := range corerules.CheckMarkupInFileSystem(files, document) {
			if finding.RuleID() == "a11y-clickable-non-interactive" && (finding.String("contextualReason") != "") != contextual {
				t.Errorf("replacing %q with %q: contextual=%v, want %v", change[0], change[1], !contextual, contextual)
			}
		}
	}
}

func TestFocusOnlyClicksInSvelteTemplates(t *testing.T) {
	checkFocusSamples(t, []focusSample{
		{"bound element", `<script>
  let area;
  const find = () => { if (disabled) return; area.focus(); };
</script>
<div on:click={find}>Find</div>
<input bind:this={area} />`, map[string]string{
			"if (disabled) return;": "mode = 'menu';",
			"const find":            "export let find",
			"on:click={find}":       "on:click={find} on:click",
			"bind:this={area}":      "bind:this={other}",
			"<input ":               `<input tabindex="-1" `,
		}},
	}, func(source string) *template.MarkupDocument {
		return template.TemplateDocument("palette.svelte", source, template.DialectSvelte, nil)
	})
}

// The field stands beside the clicked element here, so no other check explains the click away.
func TestFocusTargetsThatStayVisible(t *testing.T) {
	const wrapper = `function Field() {
  const target = useRef<HTMLInputElement>(null);
  return <div><p onClick={() => target.current?.focus()}>Name</p>%FIELD%</div>;
}`
	read := func(source string) *template.MarkupDocument {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/field.tsx", Path: "/r/field.tsx"}, source, core.ScriptKindTSX)
		return a11ycore.JSXDocument(file, "field.tsx")
	}
	field := func(markup string) string { return strings.Replace(wrapper, "%FIELD%", markup, 1) }
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"native field":          {field(`<input ref={target} />`), true},
		"field component":       {field(`<TagInput ref={target} />`), true},
		"component of any name": {field(`<RovingItem ref={target} />`), false},
		"hidden field":          {field(`<input type="hidden" ref={target} />`), false},
		"field declared here":   {field(`<TagInput ref={target} />`) + "\nconst TagInput = styled.input({});", true},
		"contradicted name":     {field(`<TagInput ref={target} />`) + "\nconst TagInput = ({ ref }) => <input ref={ref} tabIndex={-1} />;", false},
		"script with an error":  {field(`<input ref={target} />`) + "\nconst broken = ;", false},
		"editor view of a class": {`import Code from '@uiw/react-codemirror';
class Note extends Component { render() { return <div><p onClick={() => this.view.focus()}>Body</p><Code onCreateEditor={view => { this.view = view; }} /></div>; } }`, true},
		"another field of a class": {`class Note extends Component { render() { return <div><p onClick={() => this.view.focus()}>Body</p><input ref={node => { this.value = node; }} /></div>; } }`, false},
		"field of another class": {`class Search extends Component { render() { return <input ref={node => { this.box = node; }} />; } }
class Results extends Component { render() { return <div><p onClick={() => this.box.focus()}>Rows</p><Grid innerRef={node => { this.box = node; }} /></div>; } }`, false},
	} {
		t.Run(name, func(t *testing.T) { assertClickContext(t, read(sample.source), sample.contextual) })
	}
}
