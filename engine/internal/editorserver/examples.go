package editorserver

// The illustrative examples of the rules come from the rule data; see ruledata.

import "github.com/loadwise-dev/loadwise/engine/internal/ruledata"

type fixExample = ruledata.Example

var (
	scriptLanguages        = ruledata.ScriptLanguages
	scriptLanguage         = ruledata.ScriptLanguage
	sourceExample          = ruledata.SourceExample
	maintainabilityExample = ruledata.MaintainabilityExample
)
