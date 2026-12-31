package syntaxops

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	loadwiseconfig "github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// lib/shared/fix/fix-private-types.ts: the errors of an application's own type and declaration check with some files
// replaced, for the `verified-private-types` recipe.

type projectErrorsInput struct {
	// Config is the absolute path of the application's tsconfig.
	Config    string     `json:"config"`
	Overrides []textFile `json:"overrides"`
	// Run names one fix run, as in typesInput.
	Run string `json:"run"`
}

type projectError struct {
	Code    int32  `json:"code"`
	Message string `json:"message"`
}

type projectErrorsResult struct {
	// Roots are the files the config lists; null for a config that cannot be read, has errors or references projects.
	Roots  []string       `json:"roots"`
	Errors []projectError `json:"errors"`
}

// firstCurrentMajor is the first TypeScript version whose defaults the bundled compiler has: ambient @types are
// opt-in and `baseUrl` no longer resolves modules.
const firstCurrentMajor = 6

// usesOlderTypeScript says whether the project installed a TypeScript with the defaults of version 5.
func (run *fixRun) usesOlderTypeScript(directory string) bool {
	// Workspaces may hoist TypeScript. The closest manifest wins even when malformed.
	text, ok := tspath.ForEachAncestorDirectory(directory, func(parent string) (string, bool) {
		return run.disk.ReadFile(tspath.CombinePaths(parent, "node_modules/typescript/package.json"))
	})
	if !ok {
		return false
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(text, "\uFEFF")), &manifest) != nil {
		return false
	}
	major, _, _ := strings.Cut(manifest.Version, ".")
	installed, err := strconv.Atoi(major)
	return err == nil && installed < firstCurrentMajor
}

// applicationConfig is the config as the recipe type-checks it: nothing emitted, declarations checked.
func (run *fixRun) applicationConfig(fileName string) *tsoptions.ParsedCommandLine {
	directory := tspath.GetDirectoryPath(fileName)
	overridden := &core.CompilerOptions{NoEmit: core.TSTrue, NoCheck: core.TSFalse, Declaration: core.TSTrue}
	configHost := newHost(newOverlayFS(run.disk, nil), directory, &run.sources)
	parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(fileName, overridden, nil, configHost, nil)
	loadwiseconfig.Tolerate(parsed, fileName, configHost.FS(), directory)
	if parsed == nil || len(parsed.Errors) > 0 || len(parsed.ProjectReferences()) > 0 {
		return nil
	}
	options := parsed.ParsedConfig.CompilerOptions.Clone()
	if run.usesOlderTypeScript(directory) {
		if options.Types == nil {
			options.Types = []string{"*"}
		}
		engine.WithoutBaseURL(options)
	}
	config := tsoptions.NewParsedCommandLine(options, parsed.ParsedConfig.FileNames, tspath.ComparePathsOptions{
		UseCaseSensitiveFileNames: run.disk.UseCaseSensitiveFileNames(), CurrentDirectory: directory,
	})
	config.ConfigFile = parsed.ConfigFile
	return config
}

func projectErrors(input projectErrorsInput) (any, error) {
	runMutex.Lock()
	defer runMutex.Unlock()
	run := runNamed(input.Run)
	result := projectErrorsResult{Errors: []projectError{}}
	fileName := normalized(input.Config)
	config := run.applicationConfig(fileName)
	if config == nil {
		return result, nil
	}
	result.Roots = append([]string{}, config.ParsedConfig.FileNames...)
	files := newOverlayFS(run.disk, byFile(input.Overrides))
	program := newProgram(config, newHost(files, tspath.GetDirectoryPath(fileName), &run.sources))
	for _, diagnostic := range quality.PreEmitErrors(program) {
		result.Errors = append(result.Errors, projectError{diagnostic.Code(), flattened(diagnostic)})
	}
	return result, nil
}
