package lwconfig

// Command lines written for the TypeScript engine, which 0.13 removed.

import (
	"slices"
	"strings"
)

// RemovedEngine answers an option that selected the TypeScript engine.
func RemovedEngine(option string) *Error {
	return usageError("The TypeScript engine was removed in Loadwise 0.13; remove " + option + " from the command.")
}

// removedEngineOption refuses the options of `check` that selected the TypeScript engine, which it never parsed itself.
func removedEngineOption(args []string) error {
	if end := slices.Index(args, "--"); end >= 0 {
		args = args[:end]
	}
	for index, argument := range args {
		engine, attached := strings.CutPrefix(argument, "--engine=")
		if argument == "--engine" && index+1 < len(args) {
			engine, attached = args[index+1], true
		}
		switch {
		case argument == "--native":
			return RemovedEngine(argument)
		case attached && (engine == "js" || engine == "native"):
			return RemovedEngine("--engine " + engine)
		}
	}
	return nil
}
