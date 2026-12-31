package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestMixedCasePageExtensionsPreservePaths(t *testing.T) {
	const source = "/App/Page.Ts"
	const markup = "/App/Device.component.HtMl"
	files := vfstest.FromMap(map[string]string{
		source:                     `const name: string = "test"`,
		"/App/Device.component.ts": `@Component({templateUrl: "./Device.component.HtMl"}) export class DeviceComponent {}`,
		"/App/Device.MODULE.TS": `import {FormsModule} from "@angular/forms";
@NgModule({imports: [FormsModule], declarations: [DeviceComponent]}) export class DeviceModule {}`,
	}, true)
	if parsed := parseScript("/App/Window.TsX", "const view = <div/>"); len(parsed.Diagnostics()) != 0 {
		t.Fatal("mixed-case TSX was not parsed as JSX")
	}
	script := readPageScript(files, source)
	if script == nil || script.root.AsSourceFile().ScriptKind != core.ScriptKindTS {
		t.Fatal("mixed-case TypeScript page script was not parsed as TypeScript")
	}
	context := &RuleContext{FileSystem: files}
	context.Document = &template.MarkupDocument{File: markup}
	if !declaringModuleImportsForms(templateOwner(context), context) {
		t.Fatal("lost the Angular template owner or its declaring module")
	}
}
