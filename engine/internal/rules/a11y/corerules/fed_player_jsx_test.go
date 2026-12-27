package corerules_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestJSXPlayerFedByHookRef(t *testing.T) {
	const view = `import { useVoiceRefs } from './use-voice-refs'
export function Voice() {
  const { audio } = useVoiceRefs(1)
  return <audio ref={audio} autoPlay />
}`
	change := func(old, replacement string) string { return strings.Replace(view, old, replacement, 1) }
	files := vfstest.FromMap(map[string]string{"/app/use-voice-refs.ts": `export const useVoiceRefs = (id) => {
  const audio = useRef(null)
  useEffect(() => { if (audio.current) audio.current.srcObject = stream }, [stream])
  return { audio }
}`}, true)
	for source, want := range map[string]bool{
		view: true,
		change("useVoiceRefs(1)", "useRef(null)"):                                          false,
		change(" />", ">{renderSources()}</audio>"):                                        false,
		view + "\nfunction Clip({ audio }) { return null }":                                false,
		change("  return", "  useEffect(() => { audio.current.src = url }, [])\n  return"): false,
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/view.tsx", Path: "/app/view.tsx"}, source, core.ScriptKindTSX)
		findings := corerules.CheckMarkupInFileSystem(files, a11ycore.JSXDocument(file, "view.tsx"))
		index := slices.IndexFunc(findings, func(finding *rule.Finding) bool { return finding.RuleID() == "a11y-media-autoplay" })
		if index < 0 || (findings[index].String("contextualReason") != "") != want {
			t.Errorf("%s: want contextual=%v", source, want)
		}
	}
}
