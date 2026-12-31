package authorship

import (
	"fmt"
	"testing"
)

func TestManifestsCountPastTheScriptLimit(t *testing.T) {
	inventory := []string{}
	for index := range maxProducers + 1 {
		inventory = append(inventory, fmt.Sprintf("tools/build-%d.js", index))
	}
	inventory = append(inventory, "web/package.json")
	written := findWrittenFiles(inventory, func(file string) string {
		if file == "web/package.json" {
			return `{"scripts":{"types":"openapi-tool api.yaml -o src/api.ts"}}`
		}
		return "fs.writeFileSync('out/" + file + "', text)"
	}, 4)
	for file, want := range map[string]bool{"web/src/api.ts": true, "web/src/list.ts": false, "out/tools/build-0.js": true, "out/tools/build-400.js": false} {
		if got := written.include(file); got != want {
			t.Errorf("%s: got %v", file, got)
		}
	}
}
