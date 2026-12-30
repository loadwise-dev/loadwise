package checkrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// scanCarrier is a file system that carries the scan the schema checks read process.cwd() and their caches from.
type scanCarrier struct {
	vfs.FS
	scan    *rule.Scan
	program *rule.Program
	skipped []model.SkippedFile
}

func (carrier *scanCarrier) ReportSchemaSkip(file, reason string) {
	skip := model.SkippedFile{File: carrier.scan.RelativeToWorkingDirectory(file), Reason: reason}
	if !slices.Contains(carrier.skipped, skip) {
		carrier.skipped = append(carrier.skipped, skip)
	}
}

func (carrier *scanCarrier) LoadwiseScan() *rule.Scan       { return carrier.scan }
func (carrier *scanCarrier) LoadwiseProgram() *rule.Program { return carrier.program }
func (carrier *scanCarrier) LoadwiseMigrationCache() *schema.MigrationCache {
	if provider, ok := carrier.FS.(schema.MigrationCacheProvider); ok {
		return provider.LoadwiseMigrationCache()
	}
	return nil
}
func (carrier *scanCarrier) ReadFileBytes(path string) ([]byte, bool) {
	if reader, ok := carrier.FS.(interface{ ReadFileBytes(string) ([]byte, bool) }); ok {
		return reader.ReadFileBytes(path)
	}
	text, ok := carrier.FS.ReadFile(path)
	return []byte(text), ok
}

// startSchemaScan starts the Prisma schema checks of the source child that runs argv, so they read migrations beside
// its program scans; plan.Options.StartSchemaScan.
func (c *Context) startSchemaScan(argv []string, source *workspace.Source) plan.SchemaFindings {
	if !slices.ContainsFunc(source.Commands, func(command string) bool { return command != "a11y" }) {
		return nil
	}
	values, err := parseSourceArgv(argv)
	// The changed-line scope that limits these checks is known only once the plan is done, so sourceRuns runs them.
	if err != nil || values.staged || values.changedSince != "" {
		return nil
	}
	roots := c.schemaRoots(values.project, source.Workspace)
	var findings []*rule.Finding
	var skipped []model.SkippedFile
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("the Prisma schema checks panicked: %v", recovered)
			}
		}()
		findings, skipped, err = c.prismaSchemaFindings(roots)
	}()
	return func() ([]*rule.Finding, []model.SkippedFile, error) {
		<-done
		return findings, skipped, err
	}
}

// schemaRoots are the folders whose schemas and migrations are checked: the root of each project. Packages without a
// config are not projects of their own, so a folder that holds only those is checked as a whole, and nothing above it.
func (c *Context) schemaRoots(project string, packages *workspace.Workspace) *jskit.Set[string] {
	if packages == nil {
		return c.projectRoots([]string{project})
	}
	if !packages.ReadOnly || len(packages.Configs) > 0 {
		return c.projectRoots(packages.Configs)
	}
	roots := jskit.NewSet[string]()
	roots.Add(system.NormalizeSlashes(c.Env.Resolve(project)))
	return roots
}

func (c *Context) projectRoots(projects []string) *jskit.Set[string] {
	roots := jskit.NewSet[string]()
	for _, project := range projects {
		roots.Add(system.NormalizeSlashes(c.Env.FindProjectRoot(c.Env.Resolve(project))))
	}
	return roots
}

// prismaSchemaFindings is appendPrismaSchemaFindings of lib/performance/cli/prisma-schema-findings.ts: the redundant
// indexes of every project root's schema and migrations, then the foreign keys of its schema.prisma. A changed-line
// scope keeps the redundant indexes of changed files and checks foreign keys only for changed schema sources.
func (c *Context) prismaSchemaFindings(roots *jskit.Set[string]) ([]*rule.Finding, []model.SkippedFile, error) {
	redundant := rule.DirectFor("perf", "checkRedundantSchemaIndexes")
	schemaFile := rule.DirectFor("perf", "checkSchemaFile")
	if redundant == nil || schemaFile == nil {
		return nil, nil, errors.New("The Prisma schema checks failed: this engine does not register them.")
	}
	baseFS := vfs.FS(observed.FS())
	if c.Session != nil {
		baseFS = c.Session.FS()
	}
	carrier := &scanCarrier{FS: baseFS}
	carrier.scan = &rule.Scan{CurrentDirectory: system.NormalizeSlashes(c.Env.Cwd), FS: carrier, SQLParser: true}
	if standalone := c.check.Standalone; standalone != nil {
		carrier.scan.Snapshot = standalone.Snapshot
	}
	carrier.program = &rule.Program{Scan: carrier.scan, FS: carrier}
	var scope *changedFiles
	// A full run starts this before the plan is done, so only a changed-lines run may read the plan.
	if values := c.check.Values; (values.Staged || values.ChangedSince != nil) && c.Plan.ChangedLines.Source != nil {
		scope = &changedFiles{c.Plan.ChangedLines.Source}
	}
	// Both a workspace root and a nested package can discover the same
	// migration. Keep distinct indexes and dialect-specific advice at one site.
	type indexReport struct {
		file, ruleID, message, suggestion, redundant, covering string
		line, column                                           int
	}
	reportedBy := make(map[indexReport]string)
	reportedElsewhere := func(root string, finding *rule.Finding) bool {
		key := indexReport{
			file: finding.File(), line: finding.Line(), column: finding.Column(), ruleID: finding.RuleID(),
			message: finding.String("message"), suggestion: finding.String("suggestion"),
			redundant: finding.String("redundantIndex"), covering: finding.String("coveringIndex"),
		}
		if previous, seen := reportedBy[key]; seen {
			return previous != root
		}
		reportedBy[key] = root
		return false
	}
	var findings []*rule.Finding
	for _, root := range roots.Values() {
		options, err := json.Marshal(map[string]string{"dialect": schema.ProjectDialect(carrier, root)})
		if err != nil {
			return nil, nil, err
		}
		found, err := redundant.Run(&rule.DirectCall{Scan: carrier.scan, Program: carrier.program, Root: root,
			Arguments: map[string]json.RawMessage{"options": options}})
		if err != nil {
			return nil, nil, fmt.Errorf("The Prisma schema checks failed: %w", err)
		}
		for _, finding := range found {
			if scope != nil && (finding.File() == "" || !scope.isChanged(c.Env.Resolve(finding.File()))) {
				continue
			}
			if roots.Len() > 1 && reportedElsewhere(root, finding) {
				continue
			}
			findings = append(findings, finding)
		}
	}
	for _, root := range roots.Values() {
		if scope != nil {
			// The index pass has already resolved this root's configured builder.
			loaded, _ := schema.SchemaInventory(carrier.program).Schemas.Get(root)
			if !scope.includesPrismaSchema(c.Env.Resolve(root), loaded) {
				continue
			}
		}
		found, err := schemaFile.Run(&rule.DirectCall{Scan: carrier.scan, Program: carrier.program, Root: root})
		if err != nil {
			return nil, nil, fmt.Errorf("The Prisma schema checks failed: %w", err)
		}
		findings = append(findings, found...)
	}
	return findings, carrier.skipped, nil
}

// changedFiles are the files of a changed-line scope, keyed by system.FileKey.
type changedFiles struct {
	lines map[string][]changes.LineRange
}

func (scope *changedFiles) isChanged(file string) bool {
	_, changed := scope.lines[system.FileKey(file)]
	return changed
}

func (scope *changedFiles) includesPrismaSchema(root string, loaded *model.PrismaSchema) bool {
	if loaded != nil && loaded.BuilderFile != "" {
		return scope.isChanged(loaded.BuilderFile)
	}
	return scope.hasPrismaFileUnder(root)
}

func (scope *changedFiles) hasPrismaFileUnder(root string) bool {
	prefix := strings.TrimRight(system.FileKey(root), `\/`)
	for file := range scope.lines {
		// The separator keeps a sibling such as `app2` out of `app`.
		below, found := strings.CutPrefix(file, prefix)
		if found && strings.IndexAny(below, `\/`) == 0 && strings.EqualFold(filepath.Ext(below), ".prisma") {
			return true
		}
	}
	return false
}
