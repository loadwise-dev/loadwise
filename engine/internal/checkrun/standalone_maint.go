package checkrun

// `loadwise maint`: the standalone maintainability command.

import (
	"errors"
	"fmt"
	iofs "io/fs"
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func (s *standaloneRun) maint() (*Result, error) {
	args, c := s.args, s.context
	directory := "."
	if len(args.Positionals) > 0 {
		directory = args.Positionals[0]
	}
	root := s.resolve(directory)
	if info, err := observed.Stat(root); err != nil || !info.IsDir() {
		return nil, plain("Expected a project directory.")
	}
	if _, err := workspace.SelectedDirectoriesFrom(s.options.Cwd, root, args.Multiples["workspace"]); err != nil {
		return nil, commandError(err.Error())
	}
	scope, err := s.maintChanges(root)
	if err != nil {
		return nil, err
	}
	check := s.checkOptions(root)
	empty := scope != nil && len(scope.Maint.Files) == 0
	if !empty || check.Values.Config != nil || len(check.Values.Ignore) > 0 {
		check.Settings, err = lwconfig.LoadWith(lwconfig.LoadOptions{Directory: root, Explicit: check.Values.Config,
			Ignore: check.Values.Ignore, Cwd: s.options.Cwd, Getenv: s.getenv})
		if err != nil {
			return nil, err
		}
	}
	if config := args.value("config"); config != nil {
		check.Standalone.PolicyFile = s.resolve(*config)
	}
	if empty {
		if check.Settings != nil {
			s.note(check.Settings.Notes...)
		}
		if filename := check.Standalone.PolicyFile; filename != "" {
			policy, err := lwconfig.ReadPolicyFile(filename)
			if err != nil {
				return nil, err
			}
			if _, err := lwconfig.PolicyFromConfig(policy); err != nil {
				return nil, commandError(err.Error())
			}
		}
		return s.maintWithoutChangedFiles(root)
	}
	c.Plan = &plan.Plan{Check: check, Directory: check.Directory, ChangedLines: scope}
	var child plan.Child
	if graph := args.value("graph"); graph != nil {
		scan, err := s.graphScan(*graph, directory, root)
		if err != nil {
			s.note(check.Settings.Notes...)
			return nil, err
		}
		child = plan.Child{Pillars: []string{maintCommand}, Argv: []string{maintCommand, directory}, Maint: scan}
	} else {
		if scope != nil {
			check.ChangedMaintFiles = append([]string{}, scope.Maint.Files...)
		}
		built := s.planOptions().BuildStandaloneMaint(check, directory, root, s.getenv)
		child = built.Children[0]
		c.Plan.CheckFolder = built.CheckFolder
	}
	c.Plan.Children = []plan.Child{child}
	scan := child.Maint.Wait()
	if scan.Err != nil {
		s.note(scan.Stderr...)
		return nil, scan.Err
	}
	s.showEveryNamedFinding()
	finished, err := c.maintRun(&child)
	if err != nil {
		return nil, err
	}
	if s.fix != nil {
		s.maintFixOutput(root, scan.Report, finished)
	}
	result, err := s.result(finished)
	if err != nil {
		return nil, err
	}
	if args.value("graph") == nil && scope == nil && s.fix == nil {
		s.notifyEditor(root)
	}
	return result, nil
}

// maintChanges is readChanges of maintainability/cli.ts.
func (s *standaloneRun) maintChanges(root string) (*plan.ChangedScope, error) {
	if !s.args.changed {
		return nil, nil
	}
	switch {
	case s.args.stagedSince():
		return nil, plain("Pass --staged or --changed-since, not both.")
	case s.args.value("graph") != nil:
		return nil, plain("--staged and --changed-since cannot be combined with --graph.")
	}
	ref := s.args.text("changed-since")
	read, notices, err := changes.ReadMaintChangedRanges(root, changes.Selection{Staged: s.args.staged, Since: ref}, map[string]bool{})
	s.note(notices...)
	if err != nil {
		return nil, commandError(err.Error())
	}
	return &plan.ChangedScope{Maint: read, Staged: s.args.staged, Ref: ref}, nil
}

// maintWithoutChangedFiles is reportEmptyChanges of maintainability/cli.ts.
func (s *standaloneRun) maintWithoutChangedFiles(root string) (*Result, error) {
	run := &text.ChildRun{}
	if s.fix != nil && len(s.args.onlyIds()) > 0 {
		s.fix.findings, s.fix.noChangedFiles = []*jsv.Object{}, true
		s.maintFixOutput(root, jsv.NewObject(), run)
		return s.result(run)
	}
	switch s.args.format {
	case "json":
		run.Stdout = `{"mode":"source","scannedFiles":0,"findings":[],"contractFindingCount":0}` + "\n"
	case "sarif":
		report := jsv.NewObject()
		report.Set("mode", "source")
		report.Set("scannedFiles", float64(0))
		report.Set("findings", []any{})
		report.Set("contractFindingCount", float64(0))
		run.Stdout = s.render("sarif", []text.Entry{{Pillar: checkerKeys[maintCommand], Root: root, Report: report}}) + "\n"
	}
	return s.result(run)
}

// adjustMaint sets what a standalone report has and check's child does not: its format and its own options.
func (s *standaloneRun) adjustMaint(output *text.MaintOptions) {
	output.Format = s.args.format
	output.Render = s.render
	output.Values.Config = s.args.value("config")
	output.Values.LoadwiseConfig = s.args.value("loadwise-config")
	if s.args.text("engine") == "go" {
		output.Values.Engine = "go"
	}
}

// maintScannedPaths limit a baseline to the scanned folder; a --graph scan covers the graph instead.
func (s *standaloneRun) maintScannedPaths(root string) []string {
	if s != nil && s.args.value("graph") != nil {
		return nil
	}
	return []string{root}
}

// graphScan checks an imported dependency graph, as a scan the finish reads.
func (s *standaloneRun) graphScan(filename, directory, root string) (*plan.MaintScan, error) {
	settings := s.context.check.Settings
	section := settings.Maintainability
	if policy := s.context.check.Standalone.PolicyFile; policy != "" {
		value, err := lwconfig.ReadPolicyFile(policy)
		if err != nil {
			return nil, err
		}
		section = value
	}
	policy, err := lwconfig.PolicyFromConfig(section)
	if err != nil {
		return nil, commandError(err.Error())
	}
	// Node opens the file by its full path, which a missing one's message names; other messages keep it as given.
	if _, err := observed.Stat(s.resolve(filename)); errors.Is(err, iofs.ErrNotExist) {
		return nil, plain(fmt.Sprintf("ENOENT: no such file or directory, open '%s'", s.resolve(filename)))
	}
	value, err := lwconfig.ReadPolicyFile(filename)
	if err != nil {
		return nil, err
	}
	files, edges, err := readGraph(value)
	if err != nil {
		return nil, commandError(err.Error())
	}
	files = slices.DeleteFunc(files, func(file string) bool {
		excluded := func(name string) bool { return file == name || strings.HasPrefix(file, name+"/") }
		return slices.ContainsFunc(policy.Exclude, excluded) || settings.HasIgnore() && settings.IsIgnored(root, file, false)
	})
	fileSet := make(map[string]struct{}, len(files))
	for _, file := range files {
		fileSet[file] = struct{}{}
	}
	edges = slices.DeleteFunc(edges, func(edge model.ModuleEdge) bool {
		_, fromOK := fileSet[edge.From]
		_, toOK := fileSet[edge.To]
		return !fromOK || !toOK
	})
	boundaries := plan.FolderBoundaries(policy.Boundaries)
	found := analysis.CheckGraph(analysis.GraphInput{Files: files, Edges: edges, Boundaries: boundaries})
	found = append(found, rootunused.CheckPlacement(files, placementRules(policy.Placement))...)
	items := []any{}
	for _, finding := range found {
		converted, err := finish.FromRule(finding)
		if err != nil {
			return nil, internalFailure("maint", "a graph finding does not convert: %w", err)
		}
		items = append(items, converted)
	}
	report := jsv.NewObject()
	report.Set("mode", "graph")
	report.Set("graphFiles", float64(len(files)))
	report.Set("graphEdges", float64(len(edges)))
	report.Set("findings", items)
	return plan.ReadyMaintScan(plan.MaintScan{Root: root, Directory: directory, Stderr: settings.Notes,
		Settings: settings, Ignore: s.args.Multiples["ignore"], Boundaries: boundaries, Report: report}), nil
}

func placementRules(values []any) []*model.PlacementRule {
	rules := make([]*model.PlacementRule, len(values))
	for index, value := range values {
		object, _ := lwconfig.ObjectWithKeys(value, []string{"suffix", "under"}, "placement rule")
		suffix, _ := object.Get("suffix")
		under, _ := object.Get("under")
		rules[index] = &model.PlacementRule{Suffix: suffix, Under: under}
	}
	return rules
}

const maxSafeInteger = 1<<53 - 1

// readGraph is the shape checks checkImportedGraph makes of a graph file.
func readGraph(value any) ([]string, []model.ModuleEdge, error) {
	graph, err := lwconfig.ObjectWithKeys(value, []string{"files", "edges"}, "module graph")
	if err != nil {
		return nil, nil, err
	}
	rawFiles, _ := graph.Get("files")
	rawEdges, _ := graph.Get("edges")
	names, hasNames := rawFiles.([]any)
	links, hasLinks := rawEdges.([]any)
	if !hasNames || !hasLinks {
		return nil, nil, errors.New("Graph requires files and edges arrays.")
	}
	files := make([]string, len(names))
	known := map[string]bool{}
	for index, name := range names {
		if files[index], err = lwconfig.RelativeName(name); err != nil {
			return nil, nil, err
		}
		known[files[index]] = true
	}
	if len(known) != len(files) {
		return nil, nil, errors.New("Duplicate graph file.")
	}
	edges := make([]model.ModuleEdge, len(links))
	for index, link := range links {
		if edges[index], err = readEdge(link, known); err != nil {
			return nil, nil, err
		}
	}
	return files, edges, nil
}

func readEdge(value any, known map[string]bool) (model.ModuleEdge, error) {
	var edge model.ModuleEdge
	object, err := lwconfig.ObjectWithKeys(value, []string{"from", "to", "line", "column", "kind"}, "graph edge")
	if err != nil {
		return edge, err
	}
	get := func(key string) any {
		found, _ := object.Get(key)
		return found
	}
	if edge.From, err = lwconfig.RelativeName(get("from")); err != nil {
		return edge, err
	}
	if edge.To, err = lwconfig.RelativeName(get("to")); err != nil {
		return edge, err
	}
	if !known[edge.From] || !known[edge.To] {
		return edge, errors.New("Graph edge endpoint missing from files.")
	}
	if kind, given := object.Get("kind"); given {
		if kind != "eager" && kind != "deferred" {
			return edge, errors.New("Invalid graph edge kind.")
		}
		edge.Kind = model.ImportKind(kind.(string))
	}
	position := func(key string) (int, bool) {
		number, ok := get(key).(float64)
		return int(number), ok && number > 0 && number == math.Trunc(number) && number <= maxSafeInteger
	}
	line, hasLine := position("line")
	column, hasColumn := position("column")
	if !hasLine || !hasColumn {
		return edge, errors.New("Graph edges need one-based line and column numbers.")
	}
	edge.Line, edge.Column = line, column
	return edge, nil
}
