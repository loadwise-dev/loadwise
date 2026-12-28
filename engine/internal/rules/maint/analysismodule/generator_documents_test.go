package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDocumentPatterns(t *testing.T) {
	for config, want := range map[string][]string{
		"export default { documents: ['src/gql/**/*.ts', '!src/gql/[id].ts'],\n};": {"src/gql/**/*.ts", "!src/gql/[id].ts"},
		"documents: \"src/**/*.graphql\"\n":                                        {"src/**/*.graphql"},
		"documents: src/**/*.graphql\n":                                            {"src/**/*.graphql"},
		"documents:\n  - 'src/a/*.ts'\n  - src/b/*.ts\ngenerates:\n  - x\n":        {"src/a/*.ts", "src/b/*.ts"},
		"export default { documents: queries }":                                    nil,
		"{ documents: ['a/*.ts'],\r\n  schema: 'b/schema.graphql',\r\n}":           {"a/*.ts"},
		"documents: [\n  // 'old/*.ts',\n  'new/*.ts', /* 'x/*.ts' */\n],\n":       {"new/*.ts"},
	} {
		if got := documentPatterns(config); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", config, got, want)
		}
	}
}

func TestDocumentsOutsideThePatternsStayUnused(t *testing.T) {
	const query = "import gql from 'tag'\nexport const FIND = gql`query { order { id } }`\n"
	expectReasons(t, map[string]string{
		"src/gql/operations/find.ts": query, "src/gql/external/find.ts": query,
		"src/config/codegen.ts": "export default { documents: ['src/gql/operations/**/*.ts'] }\n",
	}, map[string]string{"src/gql/operations/find.ts": documentReason, "src/gql/external/find.ts": ""})
}

func TestEachGeneratorConfigCoversItsOwnDocuments(t *testing.T) {
	inventory := []string{"web/package.json", "web/codegen.ts", "api/package.json", "api/codegen.ts"}
	files := map[string]string{
		"/repo/web/codegen.ts": "export default { documents: queries }",
		"/repo/api/codegen.ts": "export default { documents: ['src/**/*.ts', '!**/skip.ts'] }",
	}
	documents := readGeneratorDocuments(scannedProject{root: "/repo", fileSystem: vfstest.FromMap(files, true)}, inventory)
	for file, want := range map[string]bool{
		"web/src/a.ts": true, "web/src/skip.ts": true, "api/src/a.ts": true, "api/src/skip.ts": false,
		"api/other/a.ts": false, "tools/a.ts": false,
	} {
		if got := documents.cover(file); got != want {
			t.Errorf("%s: covered = %v, want %v", file, got, want)
		}
	}
}
