package tsconfig

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// generatedFolders are the folders tools are known to write on install or build, each with the command that
// regenerates the configs inside.
var generatedFolders = []struct {
	folder *regexp.Regexp
	hint   string
}{
	{generatedFolder(`nuxt`), "Run `nuxi prepare` for full coverage."},
	{generatedFolder(`svelte-kit`), "Run `svelte-kit sync` for full coverage."},
	{generatedFolder(`astro`), "Run `astro sync` for full coverage."},
	{generatedFolder(`nitro`), "Run `nitro prepare` for full coverage."},
	{generatedFolder(`next`), "Run `next typegen` for full coverage."},
	{generatedFolder(`output`), "Run the framework build for full coverage."},
	{generatedFolder(`react-router`), "Run `react-router typegen` for full coverage."},
	{generatedFolder(`wxt`), "Run `wxt prepare` for full coverage."},
}

const unknownGeneratorHint = "Run the tool that generates it for full coverage."

func generatedFolder(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[\\/])\.` + name + `[\\/]`)
}

// IsGenerated reports that a missing config is one a tool has not written yet: it lies in a known tool's folder, or
// in any dot-folder below fromFolder, the folder of the config that names it, except `.config`, where people keep
// configs they write themselves. Dot-folders above the project say nothing about the config.
func IsGenerated(fromFolder, missing string) bool {
	if knownGeneratorHint(missing) != "" {
		return true
	}
	relative := tspath.NormalizeSlashes(missing)
	if tspath.IsRootedDiskPath(relative) {
		relative = tspath.GetRelativePathFromDirectory(tspath.NormalizeSlashes(fromFolder), relative, tspath.ComparePathsOptions{})
	}
	folders := strings.Split(relative, "/")
	for _, folder := range folders[:len(folders)-1] {
		switch {
		case folder == "." || folder == ".." || folder == ".config":
		case strings.HasPrefix(folder, "."):
			return true
		}
	}
	return false
}

// GeneratedHint tells how to regain the coverage a missing base costs, "" for an uninstalled package. A missing
// relative or rooted base is only tolerated when it is generated.
func GeneratedHint(missing string) string {
	if hint := knownGeneratorHint(missing); hint != "" {
		return hint
	}
	if rootedOrRelative.MatchString(missing) {
		return unknownGeneratorHint
	}
	return ""
}

func knownGeneratorHint(path string) string {
	for _, generated := range generatedFolders {
		if generated.folder.MatchString(path) {
			return generated.hint
		}
	}
	return ""
}
