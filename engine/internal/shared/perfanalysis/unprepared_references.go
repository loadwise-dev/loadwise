// Port of lib/performance/analysis/unprepared-references.ts.
package perfanalysis

import (
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// ReferencePlan is the TS `ReferencePlan` interface.
type ReferencePlan struct {
	// Followed: references to visit; a missing one outside a generated folder stays here so it fails as a config
	// mistake.
	Followed []string
	// Unprepared: references into a generated folder (`.nuxt`, `.svelte-kit`, ...) whose config was never generated.
	Unprepared []string
}

// PlanReferences: a Nuxt 4 root tsconfig.json only references the configs `nuxi prepare` writes into `.nuxt/`, so
// every fresh checkout references configs that do not exist yet. Those are left out rather than failing the scan.
func PlanReferences(fileSystem vfs.FS, referencePaths []string) ReferencePlan {
	plan := ReferencePlan{Followed: []string{}, Unprepared: []string{}}
	for _, reference := range referencePaths {
		// fs.statSync(reference, { throwIfNoEntry: false }) finds a file or a folder.
		missing := !fileSystem.FileExists(reference) && !fileSystem.DirectoryExists(reference)
		if missing && sharedcore.IsGeneratedConfigPath(reference) {
			plan.Unprepared = append(plan.Unprepared, reference)
		} else {
			plan.Followed = append(plan.Followed, reference)
		}
	}
	return plan
}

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
