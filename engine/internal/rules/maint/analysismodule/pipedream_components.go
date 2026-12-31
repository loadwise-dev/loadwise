package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	pipedreamFolders = regexp.MustCompile(`^(?:actions|sources)/[^/]+/[^/]+\.(?:mjs|[jt]s)$`)
	pipedreamKey     = regexp.MustCompile(`\bkey:\s*["']`)
	pipedreamVersion = regexp.MustCompile(`\bversion:\s*["']`)
)

// pipedreamLoads covers the components of a Pipedream app: the platform publishes each action and source that has its
// own key and version. A helper beside them has neither.
func pipedreamLoads(here loadingPackage) []configuredLoad {
	if name, _ := valueOf(here.manifest, "name").(string); !strings.HasPrefix(name, "@pipedream/") {
		return nil
	}
	return []configuredLoad{{reason: "Pipedream publishes this component by its key and loads it by its path, so no import is expected.", holds: func(relative string) bool {
		if !pipedreamFolders.MatchString(relative) {
			return false
		}
		text := readSmallFile(here.project.fileSystem, here.project.root, nodepath.Posix.Join(here.directory, relative))
		return pipedreamKey.MatchString(text) && pipedreamVersion.MatchString(text)
	}}}
}
