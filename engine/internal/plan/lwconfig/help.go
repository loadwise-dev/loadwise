package lwconfig

import "slices"

// HelpRequested is checkHelpFlag of lib/shared/check-options.ts after what bin/loadwise.ts does first: --help is
// answered when the options parse, whatever their values, the directory or the project say.
func HelpRequested(argv []string, getenv func(string) string) bool {
	if !slices.Contains(argv, "--help") && !slices.Contains(argv, "-h") {
		return false
	}
	args, err := Preprocess(argv, getenv)
	if err != nil || len(args) == 0 || args[0] != "check" {
		return false
	}
	rest, _, err := extractBaselineFlags(args[1:])
	if err != nil {
		return false
	}
	parsed, err := parseCheckValues(rest)
	return err == nil && parsed.booleans["help"]
}
