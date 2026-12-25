package engine

import (
	"encoding/json"
	"errors"
	"runtime"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func replayMaintArchitecture(golden *fixtureGolden) ([]json.RawMessage, error) {
	args := golden.Policy
	switch golden.Entry {
	case "validateDataAccess":
		return nil, unsupported("validateDataAccess runs in Node before the engine receives the validated policy")
	case "checkPlacement":
		return replayPlacement(args)
	case "checkGraph":
		var input analysis.GraphInput
		if err := json.Unmarshal(args["input"], &input); err != nil {
			return nil, err
		}
		return maintFindings(analysis.CheckGraph(input))
	case "analyzeArchitecture":
		return replayArchitectureFiles(golden)
	}
	var file string
	if err := json.Unmarshal(args["file"], &file); err != nil {
		return nil, err
	}
	options, err := maintCompilerOptions(args["compilerOptions"])
	if err != nil {
		return nil, err
	}
	resolve := maintResolver(args["resolve"])
	source := maintSource(golden)
	if golden.Entry == "collectEdges" {
		return maintData(edgeRecords(architecture.CollectEdges(source, file, resolve, options)))
	}
	var policy struct {
		Modules struct {
			Values []string `json:"$set"`
		}
		LocalPaths, AllowedPaths []string
		TypescriptExecution      model.TypescriptExecution
	}
	if err := json.Unmarshal(args["policy"], &policy); err != nil {
		return nil, err
	}
	return maintFindings(architecturequalitydata.CheckDataAccess(source, file, resolve, &model.DataAccessPolicy{
		Modules: jskit.NewSet(policy.Modules.Values...), LocalPaths: policy.LocalPaths,
		AllowedPaths: policy.AllowedPaths, TypescriptExecution: policy.TypescriptExecution,
	}, options))
}

func replayArchitectureFiles(golden *fixtureGolden) ([]json.RawMessage, error) {
	var files []struct {
		File, FileName  string
		CompilerOptions json.RawMessage
	}
	if err := json.Unmarshal(golden.Policy["files"], &files); err != nil {
		return nil, err
	}
	input := architecture.ArchitectureInput{Resolve: maintResolver(golden.Policy["resolve"])}
	if boundaries := golden.Policy["boundaries"]; boundaries != nil {
		if err := json.Unmarshal(boundaries, &input.Boundaries); err != nil {
			return nil, err
		}
	}
	for _, file := range files {
		options, err := maintCompilerOptions(file.CompilerOptions)
		if err != nil {
			return nil, err
		}
		text, ok := golden.Files[file.FileName]
		if !ok {
			return nil, unsupported("missing architecture input %s", file.FileName)
		}
		input.Files = append(input.Files, architecture.ArchitectureFile{
			File: file.File, CompilerOptions: options, SourceFile: parseFixtureFile(golden, file.FileName, text),
		})
	}
	return maintFindings(architecture.AnalyzeArchitecture(input))
}

// Placement validation throws a JavaScript Error. Keep actual Go runtime faults visible.
func replayPlacement(args map[string]json.RawMessage) (result []json.RawMessage, err error) {
	var files []string
	if err := json.Unmarshal(args["files"], &files); err != nil {
		return nil, err
	}
	var rules []*model.PlacementRule
	if raw := args["rules"]; raw != nil {
		if raw[0] != '[' {
			return nil, errors.New("placement must be an array.")
		}
		if err := json.Unmarshal(raw, &rules); err != nil {
			return nil, err
		}
	}
	defer func() {
		if failure := recover(); failure != nil {
			thrown, ok := failure.(error)
			if _, fault := failure.(runtime.Error); !ok || fault {
				panic(failure)
			}
			err = thrown
		}
	}()
	return maintFindings(rootunused.CheckPlacement(files, rules))
}

// Edge data keeps JavaScript property order and omits fields not set by the collector.
type edgeRecord struct {
	From           string           `json:"from"`
	To             string           `json:"to"`
	Line           int              `json:"line"`
	Column         int              `json:"column"`
	Kind           model.ImportKind `json:"kind,omitempty"`
	NestForwardRef bool             `json:"nestForwardRef,omitempty"`
	ConstEnumNames []string         `json:"constEnumNames,omitempty"`
	// The recorded cases are older than this field.
	TypesOnly bool `json:"-"`
}

func edgeRecords(edges []model.ModuleEdge) []edgeRecord {
	records := make([]edgeRecord, len(edges))
	for index, edge := range edges {
		records[index] = edgeRecord(edge)
	}
	return records
}
