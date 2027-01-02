package coresuspicious

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestSwallowedCacheEscapedHandlersOnly(t *testing.T) {
	const file = "service.ts"
	padding := strings.Repeat("  Math.max(1, 2);\n", 20)
	// A clean sibling with an escape ensures the second pass has a real cache hit.
	sibling := "export function label() {\n" + padding + `return "\n"; }`
	for _, sample := range []struct{ name, call string }{
		{"identifier", `Promise.reject(1).ca\u0074ch(() => {});`},
		{"literal", `Promise.reject(1)["th\x65n"](undefined, () => {});`},
	} {
		t.Run(sample.name, func(t *testing.T) {
			source := sibling + "\nexport function run() {\n" + padding + sample.call + "\n}"
			var saved []byte
			for _, pass := range []string{"fresh", "cached"} {
				project := testprogram.New(t, map[string]string{file: source})
				index := functioncache.New(saved)
				project.Engine.Scan.Functions = index
				context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
				if found := CheckSwallowedErrors(context, file, nil); len(found) != 1 {
					t.Fatalf("%s pass reported %d findings, want one", pass, len(found))
				}
				saved = index.Encode()
				if len(saved) == 0 {
					t.Fatalf("%s pass did not retain the clean sibling", pass)
				}
			}
		})
	}
}
