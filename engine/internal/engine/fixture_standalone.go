package engine

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

func replayStandaloneFile(golden *fixtureGolden, layout *fixtureLayout) ([]*rule.Finding, error) {
	text, found := golden.Files[golden.Target]
	if !found {
		return nil, unsupported("the standalone source %s was not captured", golden.Target)
	}
	path := layout.absolute(golden.Target)
	scan, err := fixtureScan(layout, newFixtureFS(map[string]string{path: text}), golden.Config, golden.Policy)
	if err != nil {
		return nil, err
	}
	return checkStandaloneSource(scan, path, text).Findings, nil
}

// An unfiltered reliability scan also checks implementation files outside
// every program. Use only captured inputs, never the host's directory tree.
func fixtureStandalonePaths(golden *fixtureGolden, layout *fixtureLayout, planned map[string]bool) []string {
	if !slices.Contains(golden.Config.Analyzers, standalonePillar) || len(golden.Config.Files) != 0 {
		return nil
	}
	var paths []string
	for name, text := range golden.Files {
		if !isSourceInput(name) || sharedmisc.IsVendoredMinified(name) || sharedmisc.IsGeneratedPath(name) || len(text) > maxStandaloneSourceBytes {
			continue
		}
		path := layout.absolute(name)
		key := strings.ToLower(path)
		if !planned[key] {
			paths = append(paths, path)
			planned[key] = true
		}
	}
	slices.Sort(paths)
	return paths
}
