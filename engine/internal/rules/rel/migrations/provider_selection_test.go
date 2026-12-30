package migrations

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestExplicitPathsPreserveUnsupportedProvider(t *testing.T) {
	for _, sample := range []struct {
		provider, config, content, directory, file string
	}{
		{"prisma mongodb", "/p/prisma/migrations/migration_lock.toml", "provider = \"mongodb\"", "/p/prisma/migrations", "001/migration.sql"},
		{"drizzle gel", "/p/drizzle.config.ts", "export default { dialect: 'gel', out: './changes' }", "/p/changes", "001.sql"},
	} {
		t.Run(sample.provider, func(t *testing.T) {
			file := sample.directory + "/" + sample.file
			fs := vfstest.FromMap(map[string]string{
				"/p/package.json":  `{"dependencies":{"mssql":"11"}}`,
				sample.config:      sample.content,
				file:               "SELECT 1;",
				"/p/other/001.sql": "SELECT 1;",
			}, false)
			for _, selected := range []string{"/p", sample.directory, file} {
				paths := []string{selected}
				result, err := CollectPaths(fs, "/p", paths, paths, "")
				if err != nil || len(result.Files) != 0 || !slices.Equal(result.Skipped, []string{sample.provider}) {
					t.Errorf("%s: unsupported provider should override package hints: %+v %v", selected, result, err)
				}
				override, err := CollectPaths(fs, "/p", paths, paths, "sqlserver")
				if err != nil || len(override.Files) != 1 || override.Files[0].Path != file || override.Files[0].Dialect != "sqlserver" || len(override.Skipped) != 0 {
					t.Errorf("%s: explicit dialect should override provider: %+v %v", selected, override, err)
				}
			}
			paths := []string{file, "/p/other/001.sql"}
			mixed, err := CollectPaths(fs, "/p", paths, paths, "")
			if err != nil || len(mixed.Files) != 1 || mixed.Files[0].Path != paths[1] || !slices.Equal(mixed.Skipped, []string{sample.provider}) {
				t.Errorf("unrelated files should keep their own dialect: %+v %v", mixed, err)
			}
		})
	}
}
