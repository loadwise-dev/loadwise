// Port of lib/shared/workspace-manifest.ts.
package sharedcore

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// readText returns nil where TypeScript returns undefined: no filename, or a file that does not exist. The file
// system reports no error code, so a file that exists but cannot be read also reads as missing (TypeScript throws).
func readText(fileSystem vfs.FS, filename *string) *string {
	if filename == nil {
		return nil
	}
	text, found := system.ReadRawText(fileSystem, *filename)
	if !found {
		return nil
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	return &text
}

// readJson returns nil where TypeScript returns undefined.
//
// A JSON file that is not an object has none of the manifest fields read here, so it reads as
// absent fields.
func readJson(fileSystem vfs.FS, filename *string) map[string]any {
	if filename == nil {
		return nil
	}
	text := readText(fileSystem, filename)
	if text == nil {
		return nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(*text), &parsed); err != nil {
		throwError("Invalid JSON in " + *filename)
	}
	if !system.IsRecord(parsed) {
		return nil
	}
	return parsed.(map[string]any)
}

// hasField is `object?.field !== undefined` for a parsed JSON object: a JSON null is not undefined.
func hasField(object map[string]any, field string) bool {
	_, found := object[field]
	return found
}

func hasWorkspaceDeclaration(fileSystem vfs.FS, root string) bool {
	packageFile := nodeJoin(root, "package.json")
	return hasField(readJson(fileSystem, &packageFile), "workspaces") ||
		safeExists(fileSystem, nodeJoin(root, "pnpm-workspace.yaml")) ||
		safeExists(fileSystem, nodeJoin(root, "lerna.json"))
}
