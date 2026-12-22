package plan

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposureunit"
)

// modelWarnings is addModelUsage and flushModelWarnings of project-model-warnings.ts over the ModelUsage entries of
// the programs' outcomes: one line per `security.models` declaration that matched nothing.
func modelWarnings(entries []json.RawMessage) []string {
	usage := secexposureunit.ModelUsage{}
	for _, entry := range entries {
		var root [2]json.RawMessage
		var declarations [][2]json.RawMessage
		recorded := secexposureunit.ModelUsageRoot{}
		decode := func(data json.RawMessage, into any) {
			if err := json.Unmarshal(data, into); err != nil {
				stopUnsupported("an engine outcome's model usage (%v)", err)
			}
		}
		decode(entry, &root)
		decode(root[0], &recorded.Root)
		decode(root[1], &declarations)
		for _, pair := range declarations {
			declaration := secexposureunit.ModelUsageDeclaration{}
			decode(pair[0], &declaration.ConfigPath)
			decode(pair[1], &declaration.State)
			recorded.Declarations = append(recorded.Declarations, declaration)
		}
		usage = append(usage, recorded)
	}
	secexposureunit.AddModelUsage(usage)
	lines := []string{}
	secexposureunit.FlushModelWarnings(func(line string) { lines = append(lines, line) })
	return lines
}
