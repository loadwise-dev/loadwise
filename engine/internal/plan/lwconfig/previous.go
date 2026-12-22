package lwconfig

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// PreviousConfig is a LoadedConfig of lib/shared/types/settings.ts as a watching process keeps it: already validated,
// with the sections each file inherits filled in.
type PreviousConfig struct {
	Filename         string                  `json:"filename"`
	Directory        string                  `json:"directory"`
	Config           json.RawMessage         `json:"config"`
	Parent           *PreviousConfig         `json:"parent"`
	DeclarativeRules []DeclarativeImportRule `json:"declarativeRules"`
}

func (previous *PreviousConfig) loaded() (*Loaded, error) {
	if previous == nil {
		return nil, nil
	}
	parsed, err := parseJSON(string(previous.Config))
	if err != nil {
		return nil, err
	}
	config, _ := ordered(parsed).(*rule.Object)
	parent, err := previous.Parent.loaded()
	if err != nil {
		return nil, err
	}
	return &Loaded{Filename: previous.Filename, Directory: previous.Directory, Config: config, Parent: parent,
		DeclarativeRules: previous.DeclarativeRules}, nil
}

// SettingsFromPrevious is settingsFromConfig of lib/shared/config.ts; a nil config gives the defaults.
func SettingsFromPrevious(previous *PreviousConfig, ignore []string, getenv func(string) string) (*Settings, error) {
	loaded, err := previous.loaded()
	if err != nil {
		return nil, err
	}
	return createSettings(loaded, ignore, getenv), nil
}
