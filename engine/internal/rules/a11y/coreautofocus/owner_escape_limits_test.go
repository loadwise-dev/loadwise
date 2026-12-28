package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestEveryOwnerHasToRunTheFunctionOnEscape(t *testing.T) {
	const view = `export const Dialog = ({ onLeave, children }) => <div className="modal"><div className="modal-bg" onClick={onLeave} />{children}</div>;`
	const owner = `import { Dialog } from './Dialog';
export const Host = ({ leave }) => {
  useEffect(() => { document.addEventListener('keydown', (event) => { if (event.key === 'Escape') leave(); }); }, []);
  return <Dialog onLeave={leave} />;
};`
	const wrapper = `import { Dialog } from './Dialog';
export const Framed = ({ onLeave }) => <Dialog onLeave={onLeave} />;`
	const silent = `import { Dialog } from './Dialog';
export const Notice = ({ close }) => <Dialog onLeave={close} />;`
	const several = `import { Dialog } from './Dialog';
export const Notice = ({ close }) => <Dialog onLeave={() => { save(); close(); }} />;`
	const kit = `import { Dialog } from 'some-kit';
export const Host = ({ leave }) => {
  useEffect(() => { document.addEventListener('keydown', (event) => { if (event.key === 'Escape') leave(); }); }, []);
  return <Dialog onLeave={leave} />;
};`
	for name, example := range map[string]struct {
		files      map[string]string
		contextual bool
	}{
		"one owner":                {map[string]string{"/r/Host.tsx": owner}, true},
		"a wrapper hands it on":    {map[string]string{"/r/Host.tsx": owner, "/r/Framed.tsx": wrapper}, true},
		"only a wrapper":           {map[string]string{"/r/Framed.tsx": wrapper}, false},
		"another owner without it": {map[string]string{"/r/Host.tsx": owner, "/r/Notice.tsx": silent}, false},
		"another owner does more":  {map[string]string{"/r/Host.tsx": owner, "/r/Notice.tsx": several}, false},
		"the component of a kit":   {map[string]string{"/r/Host.tsx": kit}, false},
	} {
		t.Run(name, func(t *testing.T) {
			example.files["/r/Dialog.tsx"] = view
			file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/Dialog.tsx", Path: "/r/Dialog.tsx"}, view, core.ScriptKindTSX)
			document := a11ycore.JSXDocument(file, "Dialog.tsx")
			document.SourcePath = "/r/Dialog.tsx"
			for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(example.files, true), document) {
				if finding.RuleID() != "a11y-clickable-non-interactive" {
					continue
				}
				if hidden := finding.String("contextualReason") != ""; hidden != example.contextual {
					t.Errorf("contextual=%v, want %v", hidden, example.contextual)
				}
				return
			}
			t.Error("missing clickable finding")
		})
	}
}
