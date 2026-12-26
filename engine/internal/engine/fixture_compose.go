package engine

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/secfiles"
)

// Compose files are checked by the security file sweep, outside the rule units, so the runner registers their replay.
func init() {
	rule.RegisterDirect(rule.Direct{Entry: "checkCompose", Checker: "sec", Unit: "secfiles", Run: replayCheckCompose})
}

func replayCheckCompose(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, found := call.Files[call.Target]
	if !found {
		return nil, rule.Unsupported("the golden of %s records no text for its target %q", call.Entry, call.Target)
	}
	var file string
	if raw := call.Arguments["fileArgument"]; raw != nil {
		if err := json.Unmarshal(raw, &file); err != nil {
			return nil, rule.Unsupported("the fileArgument of %s is not readable: %v", call.Entry, err)
		}
	}
	return secfiles.CheckCompose(text, file), nil
}
