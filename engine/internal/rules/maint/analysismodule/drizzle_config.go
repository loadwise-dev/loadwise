package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// drizzle-kit takes any config file through --config, so projects with several databases name theirs
// drizzle.postgres.config.ts or drizzle.config.pg.ts beside the default drizzle.config.ts.
var drizzleConfigName = jsre.MustCompile(`^drizzle[\w.-]*\.config(?:\.[\w-]+)?\.(?:[cm]?[jt]s|json)$`, "")

// The names drizzle-kit finds without --config.
var defaultDrizzleConfigs = []string{"drizzle.config.ts", "drizzle.config.js", "drizzle.config.mjs", "drizzle.config.cjs", "drizzle.config.mts", "drizzle.config.cts"}

func isDrizzleConfig(name string) bool {
	return strings.HasPrefix(name, "drizzle") && drizzleConfigName.Test(name)
}

func isDefaultDrizzleConfig(name string) bool {
	return slices.Contains(defaultDrizzleConfigs, name)
}

// drizzleConfigSchemas is the `schema` entry of the drizzle config `name` in `folder`: paths, folders or globs that
// drizzle-kit loads to read every exported table.
func drizzleConfigSchemas(fileSystem vfs.FS, folder string, name string) []string {
	if strings.HasSuffix(name, ".json") {
		return stringValues(valueOf(readConfig(fileSystem, folder, name), "schema"))
	}
	sourceFile := parseScript(fileSystem, platformJoin(folder, name))
	if sourceFile == nil {
		return nil
	}
	return drizzleSchemaPaths(sourceFile)
}
