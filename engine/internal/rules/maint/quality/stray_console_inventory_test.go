package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// listingFS notes the folders whose contents a check asks for: a stored scan depends on each of them.
type listingFS struct {
	vfs.FS
	listed []string
}

func (files *listingFS) GetAccessibleEntries(path string) vfs.Entries {
	files.listed = append(files.listed, path)
	return files.FS.GetAccessibleEntries(path)
}

func TestLoggerIsSoughtInTheInventory(test *testing.T) {
	const logger = "export const logger = build();"
	for _, sample := range []struct {
		name, root, file string
		loggers          map[string]string
		inventory        []string
		contextual       bool
		searchesDisk     bool
	}{
		{"logger in another folder", "/repo", "apps/api/src/route.ts",
			map[string]string{"apps/api/src/config/logger.ts": logger}, []string{"apps/api/src/config/logger.ts"}, false, false},
		{"no logger", "/repo", "apps/api/src/route.ts", nil, nil, true, false},
		{"logger in an ignored folder", "/repo", "apps/api/src/route.ts",
			map[string]string{"apps/api/tmp/copy/logger.ts": logger}, nil, true, false},
		{"logger of a sibling package", "/repo", "apps/api/src/route.ts",
			map[string]string{"apps/api-next/src/config/logger.ts": logger}, []string{"apps/api-next/src/config/logger.ts"}, true, false},
		{"logger of a nested package", "/repo", "apps/api/src/route.ts",
			map[string]string{"apps/api/tools/package.json": "{}", "apps/api/tools/config/logger.ts": logger}, []string{"apps/api/tools/config/logger.ts"}, true, false},
		{"scan of the package", "/repo/apps/api", "src/route.ts",
			map[string]string{"apps/api/src/config/logger.ts": logger}, []string{"src/config/logger.ts"}, false, false},
		{"scan below the package", "/repo/apps/api/src", "route.ts",
			map[string]string{"apps/api/src/config/deep/logger.ts": logger}, []string{"config/deep/logger.ts"}, false, true},
		{"logger beside the scanned folder", "/repo/apps/api/src/routes", "route.ts",
			map[string]string{"apps/api/src/config/logger/index.mts": logger}, nil, false, true},
		{"logger in a usual folder beside the scanned folder", "/repo/apps/api/src", "route.ts",
			map[string]string{"apps/api/lib/Logger.mts": logger}, nil, false, true},
		{"logger far from the scanned folder", "/repo/apps/api/src", "route.ts",
			map[string]string{"apps/api/data/2024/copy/logger.ts": logger}, nil, true, true},
	} {
		test.Run(sample.name, func(test *testing.T) {
			path := sample.root + "/" + sample.file
			const text = "import 'node:http';\nconsole.error(error);"
			project := map[string]string{path: text, "/repo/.git/HEAD": "", "/repo/package.json": "{}",
				"/repo/apps/api/package.json": `{"dependencies":{"next":"16"}}`, "/repo/apps/api/logs/today/app.log": ""}
			for name, content := range sample.loggers {
				project["/repo/"+name] = content
			}
			files := &listingFS{FS: vfstest.FromMap(project, true)}
			loggers := ListLoggerFiles(sample.root, append(sample.inventory, sample.file))
			got := CheckStrayConsole(files.FS, parseTypeScript(text, path), sample.file, ConsolePolicy{Options: &core.CompilerOptions{}, LoggerFiles: loggers})
			if len(got) != 1 {
				test.Fatalf("got %d findings, want 1", len(got))
			}
			if contextual := got[0].String("contextualReason") != ""; contextual != sample.contextual {
				test.Errorf("contextual = %v, want %v", contextual, sample.contextual)
			}
			lacksProjectLogger(files, path, loggers)
			if searchedDisk := len(files.listed) > 0; searchedDisk != sample.searchesDisk {
				test.Errorf("listed %q, want a search of the disk: %v", files.listed, sample.searchesDisk)
			}
		})
	}
}
