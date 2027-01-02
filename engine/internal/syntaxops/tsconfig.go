package syntaxops

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// What a tsconfig.json or jsconfig.json lists, extends and references.

type tsconfigInput struct {
	// Config is the absolute path of the config.
	Config string `json:"config"`
}

type tsconfigResult struct {
	// Files are the files the config lists, found even when a base it extends is missing; null when the config itself
	// cannot be read.
	Files         []string `json:"files"`
	ExtendedFiles []string `json:"extendedFiles"`
	HasReferences bool     `json:"hasReferences"`
}

func tsconfig(input tsconfigInput) (any, error) {
	result, _ := readTsconfig(input.Config, newDiskFS())
	return result, nil
}

func readTsconfig(config string, disk *diskFS) (tsconfigResult, *tsoptions.ParsedCommandLine) {
	fileName := normalized(config)
	var sources sourceCache
	configHost := newHost(newOverlayFS(disk, nil), tspath.GetDirectoryPath(fileName), &sources)
	result := tsconfigResult{ExtendedFiles: []string{}}
	parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(fileName, &core.CompilerOptions{}, nil, configHost, nil)
	if parsed == nil {
		return result, nil
	}
	result.Files = append([]string{}, parsed.FileNames()...)
	result.ExtendedFiles = append(result.ExtendedFiles, parsed.ExtendedSourceFiles()...)
	result.HasReferences = len(parsed.ProjectReferences()) > 0
	return result, parsed
}
