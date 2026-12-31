package plan

import (
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
)

// startEarlyConfigs parses the configs a scan most likely takes beside the file listing and the discovery instead of
// after them, since no program can start before they are parsed. They are the project's own config, which a scan of
// programs always takes, or those of its packages when it has none. The returned function, nil when the packages are not
// wanted, receives them once they are known.
func (options Options) startEarlyConfigs(check *lwconfig.CheckOptions, parses *tsconfig.SharedParses) func(packages []string) {
	checksPrograms := slices.ContainsFunc(check.Selected, func(name string) bool { return name != "maint" && name != "a11y" })
	if options.Engine == nil || !checksPrograms || len(check.Values.Workspace) > 0 || check.IsChangedFile != nil {
		return nil
	}
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		config := filepath.Join(check.Directory, name)
		if info, err := observed.Stat(config); err == nil && info.Mode().IsRegular() {
			parses.Start([]string{config})
			return nil
		}
	}
	return parses.Start
}
