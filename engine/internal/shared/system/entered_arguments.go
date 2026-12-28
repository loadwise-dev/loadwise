package system

import "strings"

// EnteredArguments spells the paths among command-line arguments as EnteredPath does, so the folders and files a user
// names match the ones Git and the scan report. Only an argument with a folder separator, alone or as a flag's value,
// is read as a path, which leaves Git refs such as `HEAD~1` alone.
func EnteredArguments(args []string) []string {
	entered := make([]string, len(args))
	for index, argument := range args {
		flag, value := "", argument
		if name, given, found := strings.Cut(argument, "="); found && strings.HasPrefix(name, "-") {
			flag, value = name+"=", given
		}
		if strings.ContainsAny(value, `/\`) {
			value = EnteredPath(value)
		}
		entered[index] = flag + value
	}
	return entered
}
