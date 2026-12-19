// Port of lib/performance/query-loops/query-policy.ts.

package orm

import (
	"fmt"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// TODO(F-scan-program): loadQueryPolicy and validateQueryPolicy build the PerformancePolicy the CLI hands to the scan
// (lib/performance/cli/cli-policy.ts); policy loading stays in Node, which sends the finished policy to the engine, so
// only the key check other Go code can call is ported. template.ReadPolicyJsonFile decodes objects into Go maps, so the
// entry order validateQueryPolicy reports its first invalid scope in could not be kept either.

var policyTokens = jsre.MustCompile(`("(?:\\.|[^"\\])*")\s*(:)?|[{}]`, "g")

// RejectDuplicateKeys returns the TypeError the TypeScript throws (nil when no key repeats). The TypeScript default
// label is 'query policy key': callers pass it explicitly.
func RejectDuplicateKeys(contents string, label string) error {
	// JSON.parse already checked syntax. Walk only strings and object boundaries
	// because it otherwise silently discards the first declaration of a scope.
	objects := []map[string]bool{}
	for _, token := range policyTokens.All(contents) {
		switch {
		case token.Groups[0] == "{":
			objects = append(objects, map[string]bool{})
		case token.Groups[0] == "}":
			if len(objects) > 0 {
				objects = objects[:len(objects)-1]
			}
		default:
			if _, isKey := token.Group(2); !isKey {
				continue
			}
			if len(objects) == 0 {
				continue
			}
			names := objects[len(objects)-1]
			parsed, err := jskit.JSONParse(token.Groups[1])
			if err != nil {
				return err
			}
			key, _ := parsed.(string)
			if names[key] {
				return fmt.Errorf("Duplicate %s at character %d.", label, tsx.UTF16Len(contents[:token.Index])+1)
			}
			names[key] = true
		}
	}
	return nil
}
