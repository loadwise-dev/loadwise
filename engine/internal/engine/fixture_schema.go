package engine

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
)

// The fix-verification harness checks schema files outside the TypeScript programs,
// including on the rescan where a successful fix should leave no findings.
func planFixtureSchema(golden *fixtureGolden, layout *fixtureLayout, planned map[string]bool) bool {
	if golden.Entry != "verifyFix.scanProject" {
		return false
	}
	hasSchema := false
	for name := range golden.Files {
		path := strings.ToLower(layout.absolute(name))
		if strings.HasSuffix(path, ".prisma") || strings.HasSuffix(path, ".sql") {
			planned[path] = true
			hasSchema = true
		}
	}
	return hasSchema
}

func replayFixtureSchema(golden *fixtureGolden, layout *fixtureLayout, files map[string]string) ([]*rule.Finding, error) {
	scan, err := fixtureScan(layout, newFixtureFS(files), golden.Config, golden.Policy)
	if err != nil {
		return nil, err
	}
	if golden.Cwd == "" && deviceRoot.MatchString(layout.original) {
		// Node reports device paths as absolute from the checkout's separate drive.
		const checkoutDrive = "C:/"
		scan.CurrentDirectory = checkoutDrive
	}
	options, err := json.Marshal(map[string]string{"dialect": schema.ProjectDialect(scan.FS, layout.root)})
	if err != nil {
		return nil, err
	}
	call := &rule.DirectCall{Scan: scan, Root: layout.root, Arguments: map[string]json.RawMessage{"options": options}}
	var findings []*rule.Finding
	for _, entry := range []string{"checkRedundantSchemaIndexes", "checkSchemaFile"} {
		direct := rule.DirectFor("perf", entry)
		if direct == nil {
			return nil, unsupported("schema check %s is not registered", entry)
		}
		found, err := direct.Run(call)
		if err != nil {
			return nil, asUnsupported(err)
		}
		findings = append(findings, found...)
	}
	return findings, nil
}
