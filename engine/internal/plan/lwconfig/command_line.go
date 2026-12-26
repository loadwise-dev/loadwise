package lwconfig

// The command lines that are a check without saying so.

import (
	"slices"
)

// CheckArguments is a `loadwise` command line that runs a check, such as `loadwise`, `loadwise <directory>` or
// `loadwise --report-crashes check`, as `check` reads it: starting with "check".
func CheckArguments(argv []string, cwd string, getenv func(string) string) ([]string, error) {
	if _, err := Preprocess(argv, getenv); err != nil {
		return nil, err
	}
	words, _, _ := takeConcurrencyOption(argv)
	rest := slices.Clone(argv)
	checkArgs := []string{"check"}
	// The launcher's own opt-in comes before the command; `check` takes it after.
	if len(words) > 0 && words[0] == "--report-crashes" {
		words, rest = words[1:], remove(rest, words[0])
		checkArgs = append(checkArgs, "--report-crashes")
	}
	first := ""
	if len(words) > 0 {
		first = words[0]
	}
	switch {
	case first == "check":
		rest = remove(rest, first)
	case slices.Contains(recognizedCommands, first):
		return nil, usageError("The scan engine runs no `loadwise " + first + "` here.")
	default:
		if err := rejectMissingFirstArgument(first, cwd); err != nil {
			return nil, err
		}
	}
	return append(checkArgs, rest...), nil
}

// CrashFlag accepts the global prefix or a parsed check option. A value or a path after -- is not consent.
func CrashFlag(argv []string) bool {
	words, _, _ := takeConcurrencyOption(argv)
	if len(words) == 0 {
		return false
	}
	if words[0] == "--report-crashes" {
		return true
	}
	if words[0] != "check" {
		return false
	}
	rest, _, err := extractBaselineFlags(renameAllFindingsOption(words[1:]))
	if err != nil {
		return false
	}
	parsed, err := parseCheckValues(rest)
	return err == nil && parsed.booleans["report-crashes"]
}

// remove is args without the first argument equal to word.
func remove(args []string, word string) []string {
	if index := slices.Index(args, word); index >= 0 {
		return slices.Delete(args, index, index+1)
	}
	return args
}
