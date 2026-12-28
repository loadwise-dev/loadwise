package engine

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// migrationScanFiles are the files a program-less fix-verification scan with migrations reads outside the source
// analyzers: everything else (a source or markup file) would need the analyzers the Go replay does not run here.
var migrationScanFiles = []string{".sql", ".json", ".toml", ".prisma", ".d.ts"}

// replayMigrationScan is scanSourceFiles of test/shared/fix-verification.ts with migrations: the findings of the
// planned programs and schema files (of the schema files alone for a project with no source file), then the
// migration findings, which Node resolves against the root it was given.
func replayMigrationScan(golden *fixtureGolden, layout *fixtureLayout) ([]*rule.Finding, error) {
	if golden.Config.Comments {
		return nil, unsupported("the scan reads review comments (config.comments)")
	}
	files, err := fixtureFiles(golden, layout, nil)
	if err != nil {
		return nil, err
	}
	var all []*rule.Finding
	if len(golden.Config.Programs) > 0 {
		sources := *golden
		sources.Config.Migrations = false
		if all, err = replayScan(&sources, layout); err != nil {
			return nil, err
		}
	} else {
		for name := range golden.Files {
			lower := strings.ToLower(name)
			known := false
			for _, suffix := range migrationScanFiles {
				known = known || strings.HasSuffix(lower, suffix)
			}
			if !known {
				return nil, unsupported("the migration scan also analyzes %s", name)
			}
		}
		if planFixtureSchema(golden, layout, map[string]bool{}) {
			found, err := replayFixtureSchema(golden, layout, files)
			if err != nil {
				return nil, err
			}
			all = append(all, found...)
		}
	}
	direct := rule.DirectFor("rel", "checkProjectMigrations")
	if direct == nil {
		return nil, unsupported("checkProjectMigrations is not registered")
	}
	scan, err := fixtureScan(layout, newFixtureFS(files), golden.Config, golden.Policy)
	if err != nil {
		return nil, err
	}
	found, err := direct.Run(&rule.DirectCall{Scan: scan, Root: layout.root})
	if err != nil {
		return nil, asUnsupported(err)
	}
	for _, finding := range found {
		finding.Set("file", resolvedFixturePath(golden, layout, finding.File()))
	}
	return append(all, found...), nil
}

// resolvedFixturePath is path.resolve(root, file) as Node ran it: a Windows root gives backslashes, which restore
// leaves alone, so they are written against the recorded root.
func resolvedFixturePath(golden *fixtureGolden, layout *fixtureLayout, file string) string {
	if strings.Contains(golden.Root, "\\") {
		return strings.TrimRight(golden.Root, "\\/") + "\\" + strings.ReplaceAll(file, "/", "\\")
	}
	return tspath.CombinePaths(layout.root, file)
}
