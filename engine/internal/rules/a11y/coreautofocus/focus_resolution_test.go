package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestFocusTargetsResolvedThroughStringRefsAndConstructors(t *testing.T) {
	checkFocusSamples(t, []focusSample{
		{"string ref focused by a method the constructor binds", `import { Editor } from "draft-js"
class Field extends React.Component {
  constructor(props) {
    super(props)
    this.focus = () => this.refs.editor.focus()
  }
  render() {
    return <div onClick={this.focus}><label>Name</label><Editor ref="editor" /></div>
  }
}`, map[string]string{
			`this.refs.editor.focus()`: `this.refs.editor.blurAndSave()`,
			`ref="editor"`:             `ref="other"`,
			`super(props)`:             `super(props); this.focus = props.onPick`,
		}},
	}, func(source string) *template.MarkupDocument {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/field.tsx", Path: "/r/field.tsx"}, source, core.ScriptKindTSX)
		return a11ycore.JSXDocument(file, "field.tsx")
	})
}

func TestFocusTargetsInAngularInlineTemplates(t *testing.T) {
	const opening, closing = "template: `", "`"
	checkFocusSamples(t, []focusSample{
		{"a reference written in the template of a .ts component", `@Component({
  selector: 'file-body',
  ` + opening + `<div (click)="focusArea()"><ol></ol><textarea #area></textarea></div>` + closing + `
})
export class FileBody {
  @ViewChild('area') area: ElementRef<HTMLTextAreaElement>;
  focusArea(): void {
    const scroll = <number>this.offset;
    this.area?.nativeElement.focus();
  }
}`, map[string]string{
			`<textarea #area>`:               `<textarea #other>`,
			`this.area?.nativeElement.focus`: `this.save(); this.area?.nativeElement.focus`,
		}},
	}, func(source string) *template.MarkupDocument {
		start := strings.Index(source, opening) + len(opening)
		end := start + strings.Index(source[start:], closing)
		return template.TemplateDocument("body.component.ts", source, template.DialectAngular, &template.TemplateDocumentOptions{Start: start, End: &end})
	})
}
