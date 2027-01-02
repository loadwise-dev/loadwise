package ormprisma

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// MatchesGeneratedClient checks a missing client against the generator output
// in the importing package's selected schema, never a sibling's schema.
func MatchesGeneratedClient(fileSystem vfs.FS, importer, client string) bool {
	root := schema.ProjectRootOf(fileSystem, importer)
	if schema.ProjectRootOf(fileSystem, client) != root {
		return false
	}
	for _, file := range findPrismaSchemaFiles(fileSystem, root) {
		for _, block := range readBlocks(schemaSource{file: file, text: readText(fileSystem, file)}) {
			if block.kind == "generator" && generatedClientPath(block) == client {
				return true
			}
		}
	}
	return false
}

func generatedClientPath(block schemaBlock) string {
	var provider, output string
	for _, entry := range block.entries {
		name, value, _ := strings.Cut(entry.text, "=")
		switch strings.TrimSpace(name) {
		case "provider":
			provider, _ = unquote(value)
		case "output":
			output, _ = unquote(value)
		}
	}
	if provider != "prisma-client" || output == "" {
		return ""
	}
	return tspath.ResolvePath(tspath.GetDirectoryPath(block.file), output+"/client")
}
