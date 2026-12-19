// Port of lib/performance/query-loops/parallel-reads-policy.ts.
package queryloopsguard

import (
	"errors"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

var moduleName = jsre.MustCompile(`^(?:#|@(?:[\w-][\w.-]*)?\/)?[\w-][\w.-]*(?:\/[\w-][\w.-]*)*$`, "")
var parallelReadExport = jsre.MustCompile(`^[A-Za-z_$][\w$]*$`, "")

func isStableModuleName(value any) bool {
	name, ok := value.(string)
	return ok && moduleName.Test(name)
}

// ValidateParallelReads is validateParallelReads. The TypeScript throws an Error with the message; Go returns it as the error.
func ValidateParallelReads(raw any) (model.ParallelReadGroups, error) {
	entries, ok := raw.([]any)
	if !ok || len(entries) == 0 {
		return nil, errors.New("parallelReads requires a nonempty array of read groups.")
	}
	modules := jskit.NewMap[string, *jskit.Map[string, *jskit.Set[*model.ParallelReadGroup]]]()
	const invalidGroup = "Each parallelReads group requires a stable module name and at least two distinct named exports."
	for _, entry := range entries {
		if !system.IsRecord(entry) {
			return nil, errors.New(invalidGroup)
		}
		var from, rawNames any
		var keyCount int
		switch record := entry.(type) {
		case map[string]any:
			keyCount = len(record)
			from, rawNames = record["from"], record["exports"]
		case *jskit.Map[string, any]:
			keyCount = record.Len()
			from, _ = record.Get("from")
			rawNames, _ = record.Get("exports")
		}
		if keyCount != 2 || !isStableModuleName(from) {
			return nil, errors.New(invalidGroup)
		}
		var exportedNames []string
		switch names := rawNames.(type) {
		case []string:
			exportedNames = names
		case []any:
			exportedNames = make([]string, len(names))
			for i, value := range names {
				exportedNames[i], _ = value.(string)
			}
		}
		if len(exportedNames) < 2 || jskit.NewSet(exportedNames...).Len() != len(exportedNames) {
			return nil, errors.New(invalidGroup)
		}
		for _, name := range exportedNames {
			if !parallelReadExport.Test(name) {
				return nil, errors.New(invalidGroup)
			}
		}
		group := &model.ParallelReadGroup{From: from.(string), Exports: exportedNames}
		exports, exists := modules.Get(group.From)
		if !exists {
			exports = jskit.NewMap[string, *jskit.Set[*model.ParallelReadGroup]]()
			modules.Set(group.From, exports)
		}
		for _, name := range exportedNames {
			groupsOfName, exists := exports.Get(name)
			if !exists {
				groupsOfName = jskit.NewSet[*model.ParallelReadGroup]()
				exports.Set(name, groupsOfName)
			}
			groupsOfName.Add(group)
		}
	}
	return modules, nil
}
