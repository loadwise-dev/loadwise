package editorserver

// The `loadwise` settings an editor sends for each workspace folder, read defensively because any client can send any
// shape.

import (
	"encoding/json"
	"strings"
)

type settings struct {
	enabled               bool
	project, cli          string
	cliFromProject        bool
	severity              string
	codeLens              bool
	inlineRecommendations bool
	tabAutofix            bool
	useProjectCheckers    bool
}

// settingsLayer is what one source set: only the members present override the layers below.
type settingsLayer map[string]any

var severities = map[string]bool{"default": true, "error": true, "warning": true, "information": true, "hint": true}

func settingsFrom(value any) settingsLayer {
	section, ok := value.(map[string]any)
	if ok {
		if nested, isNested := section["loadwise"].(map[string]any); isNested {
			section = nested
		}
	}
	layer := settingsLayer{}
	if !ok {
		return layer
	}
	for _, name := range []string{"enabled", "codeLens", "tabAutofix", "inlineRecommendations", "useProjectCheckers"} {
		if flag, isFlag := section[name].(bool); isFlag {
			layer[name] = flag
		}
	}
	if project, ok := section["project"].(string); ok {
		layer["project"] = project
	}
	if cli, ok := section["cli"].(string); ok {
		layer["cli"] = cli
		// Set by the extension, which fills in the project's CLI when the user chose none.
		layer["cliFromProject"] = section["cliFromProject"] == true
	}
	if severity, ok := section["severity"].(string); ok && severities[severity] {
		layer["severity"] = severity
	}
	return layer
}

func mergedSettings(layers ...settingsLayer) settings {
	merged := settings{enabled: true, severity: "default", codeLens: true, inlineRecommendations: true}
	for _, layer := range layers {
		for name, value := range layer {
			switch name {
			case "enabled":
				merged.enabled = value.(bool)
			case "project":
				merged.project = value.(string)
			case "cli":
				merged.cli = value.(string)
			case "cliFromProject":
				merged.cliFromProject = value.(bool)
			case "severity":
				merged.severity = value.(string)
			case "codeLens":
				merged.codeLens = value.(bool)
			case "inlineRecommendations":
				merged.inlineRecommendations = value.(bool)
			case "tabAutofix":
				merged.tabAutofix = value.(bool)
			case "useProjectCheckers":
				merged.useProjectCheckers = value.(bool)
			}
		}
	}
	return merged
}

// scanKey holds only what changes the checkers' reports; severity and code lenses only change how they are shown.
func (s settings) scanKey() string {
	encoded, err := json.Marshal([]any{s.enabled, strings.ToValidUTF8(s.project, "\uFFFD"), s.cli, s.cliFromProject, s.useProjectCheckers})
	if err != nil {
		return ""
	}
	return string(encoded)
}
