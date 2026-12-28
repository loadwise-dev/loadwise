package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestOwnerRunsTheBackdropFunctionOnEscape(t *testing.T) {
	const view = `export const Dialog = ({ onLeave, children }) => <div className="modal"><div className="modal-bg" onClick={onLeave} />{children}</div>;`
	const owner = `import { Dialog } from './Dialog';
export class Host {
  constructor() { document.addEventListener('keydown', (event) => { if (event.key === 'Escape') this.leave(); }); }
  leave() { this.root.unmount(); }
  show() { this.root.render(<Dialog onLeave={() => this.leave()} />); }
}`
	for change, contextual := range map[[2]string]bool{
		{"", ""}: true,
		{"'Escape') this.leave()", "'Escape') this.back()"}:             false,
		{"event.key === 'Escape'", "event.key === 'Enter'"}:             false,
		{"onLeave={() => this.leave()}", "onLeave={() => this.save()}"}: false,
		{"<Dialog", "<Other"}: false,
	} {
		if !strings.Contains(owner, change[0]) {
			t.Fatalf("%q is not in the source", change[0])
		}
		files := vfstest.FromMap(map[string]string{"/r/Dialog.tsx": view, "/r/Host.tsx": strings.Replace(owner, change[0], change[1], 1)}, true)
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/Dialog.tsx", Path: "/r/Dialog.tsx"}, view, core.ScriptKindTSX)
		document := a11ycore.JSXDocument(file, "Dialog.tsx")
		document.SourcePath = "/r/Dialog.tsx"
		found := false
		for _, finding := range corerules.CheckMarkupInFileSystem(files, document) {
			if finding.RuleID() != "a11y-clickable-non-interactive" {
				continue
			}
			found = true
			if hidden := finding.String("contextualReason") != ""; hidden != contextual {
				t.Errorf("replacing %q with %q: contextual=%v, want %v", change[0], change[1], hidden, contextual)
			}
		}
		if !found {
			t.Error("missing clickable finding")
		}
	}
}
