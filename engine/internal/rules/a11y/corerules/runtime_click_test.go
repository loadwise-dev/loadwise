package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestBackdropWithReferencedContent(t *testing.T) {
	const view = `function View({ onClose }) {
	const host = useRef(null); const onCloseRef = useRef(onClose)
	useEffect(() => { document.addEventListener('keydown', (event) => { if (event.key !== 'Escape') return; onCloseRef.current() }) }, [])
	const dismiss = (event) => { if (CONDITION) return; onClose() }
	return <div onClick={dismiss}><div ref={host}>a</div></div>
}`
	for name, sample := range map[string]struct {
		condition  string
		contextual bool
	}{
		"ignores clicks on the content": {`host.current?.contains(event.target)`, true},
		"ignores clicks outside it":     {`!host.current.contains(event.target)`, false},
	} {
		source := strings.Replace(view, "CONDITION", sample.condition, 1)
		expectClickReason(t, name, source, sample.contextual)
	}
}

func expectClickReason(t *testing.T, name, source string, contextual bool) {
	t.Helper()
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.tsx"}, source, core.ScriptKindTSX)
	var reasons []string
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, a11ycore.JSXDocument(file, "a.tsx")) {
		if finding.RuleID() == "a11y-clickable-non-interactive" {
			reasons = append(reasons, finding.String("contextualReason"))
		}
	}
	if len(reasons) != 1 || (reasons[0] != "") != contextual {
		t.Errorf("%s: reasons %q, want one with a reason %v: %s", name, reasons, contextual, source)
	}
}
