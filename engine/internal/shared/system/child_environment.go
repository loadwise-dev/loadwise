// The environment of child processes. Kept in step with lib/shared/system/child-environment.ts, which the launcher
// uses.
package system

import (
	"os"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// Only `perf db` may read a connection string. Copying the whole environment for a child process
// would read it too, and no other child needs it, so the copy leaves it out.
// --url-env names an arbitrary variable only for perf db itself. Never read values to guess their type.
// This ASCII suffix pattern needs no JavaScript extensions or backtracking clock.
var connectionVariable = regexp.MustCompile(
	`(?:^|_)(?:(?:DATABASE|DB|POSTGRES|MYSQL|MONGO|MONGODB|REDIS)_(?:URL|URI|PASSWORD)|PGPASSWORD|MYSQL_PWD)$`)

func isConnectionVariable(name string) bool {
	if runtime.GOOS == "windows" {
		name = jskit.ToUpperCase(name)
	}
	return connectionVariable.MatchString(name)
}

// ChildEnvironment is the parent's environment for a child process, without connection strings, with `overrides`
// applied (an override of an existing name keeps its position). A variable the TS leaves `undefined` is absent here.
func ChildEnvironment(overrides *jskit.Map[string, string]) *jskit.Map[string, string] {
	environment := jskit.NewMap[string, string]()
	for _, entry := range os.Environ() {
		name, value, found := strings.Cut(entry, "=")
		// Windows keeps per-drive working directories as `=C:=...`; Node's process.env does not list them.
		if !found || name == "" {
			continue
		}
		if !isConnectionVariable(name) {
			environment.Set(name, value)
		}
	}
	if overrides != nil {
		overrides.Each(func(name string, value string) { environment.Set(name, value) })
	}
	return environment
}
