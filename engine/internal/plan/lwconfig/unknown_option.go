package lwconfig

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var (
	unknownOptionName = regexp.MustCompile(`^Unknown option '(--?[^'=]+)`)
	usageOption       = regexp.MustCompile(`--[a-z][a-z0-9-]*`)
)

// NameUnknownOption words the unknown option error of ParseArgs for `loadwise <command>`, with the closest option its
// usage text documents. Any other error is returned as it is.
func NameUnknownOption(err error, command, usage string) error {
	match := unknownOptionName.FindStringSubmatch(err.Error())
	if match == nil {
		return err
	}
	message := "Unknown option " + match[1] + "."
	if typed, isLong := strings.CutPrefix(match[1], "--"); isLong {
		if name, found := system.NearestMatch(typed, documentedOptions(usage)); found {
			message += " Did you mean --" + name + "?"
		}
	}
	return usageError(message + " Run loadwise " + command + " --help for the options.")
}

// RenameUnknownOption names the option the user typed in an unknown option error about the older name that replaced it.
func RenameUnknownOption(err error, older, typed string) error {
	if rest, isAboutIt := strings.CutPrefix(err.Error(), "Unknown option '"+older+"'"); isAboutIt {
		return usageError("Unknown option '" + typed + "'" + rest)
	}
	return err
}

// documentedOptions are the names of the long options usage mentions, in its order.
func documentedOptions(usage string) []string {
	var names []string
	for _, option := range usageOption.FindAllString(usage, -1) {
		if name := strings.TrimPrefix(option, "--"); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}
