package quality

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func BenchmarkStrayConsoleFile(b *testing.B) {
	const file = "src/worker.ts"
	const path = "/repo/" + file
	const handlers = 32
	var source strings.Builder
	source.WriteString("import { basename } from 'node:path';\n")
	for index := range handlers {
		fmt.Fprintf(&source, `export function processBatch%d(input: string, reporter: Console) {
  const name = basename(input);
  reporter.info(name);
  if (!name) console.warn('Empty batch', input);
  // eslint-disable-next-line no-console
  console.debug(name);
  return name;
}
`, index)
	}
	text := source.String()
	files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
	b.ReportAllocs()
	for b.Loop() {
		findings := CheckStrayConsole(files, parseTypeScript(text, path), file, ConsolePolicy{})
		if len(findings) != handlers {
			b.Fatalf("got %d console findings, want %d", len(findings), handlers)
		}
	}
}
