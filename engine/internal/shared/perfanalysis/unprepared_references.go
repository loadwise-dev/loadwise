// Port of lib/performance/analysis/unprepared-references.ts.
package perfanalysis

import (
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// UnpreparedReferencesNote is one note per config, naming each command that generates its missing references.
func UnpreparedReferencesNote(currentDirectory string, config string, unprepared []string, checksFolder bool) string {
	resolve := func(name string) string {
		return filepath.FromSlash(tspath.ResolvePath(system.NormalizeSlashes(currentDirectory), system.NormalizeSlashes(name)))
	}
	resolvedConfig := resolve(config)
	folder := filepath.Dir(resolvedConfig)
	names := make([]string, 0, len(unprepared))
	for _, reference := range unprepared {
		names = append(names, system.RelativePosix(folder, resolve(reference)))
	}
	hintSet := jskit.NewSet[string]()
	for _, reference := range unprepared {
		if hint := sharedcore.GeneratedConfigHint(reference, true); hint != "" {
			hintSet.Add(hint)
		}
	}
	coverage := "checked the project without them"
	if checksFolder {
		coverage = "checked the sources in " + folder + " with default settings"
	}
	parts := []string{
		"Note: " + resolvedConfig + " references configs that are not generated yet (" + strings.Join(names, ", ") + "); " + coverage + ".",
	}
	parts = append(parts, hintSet.Values()...)
	return strings.Join(parts, " ")
}
