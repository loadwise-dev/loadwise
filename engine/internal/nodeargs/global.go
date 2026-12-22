package nodeargs

import (
	"errors"
	"regexp"
	"slices"
	"strings"
)

var concurrencyValue = regexp.MustCompile(`^(?:off|auto|[1-9]\d*)$`)

// GlobalOptions is what bin/loadwise.ts does to every command line before the command parses it: it takes out
// --concurrency, which it validates (also from LOADWISE_CONCURRENCY), and renames --all-findings.
func GlobalOptions(args []string, getenv func(string) string) ([]string, error) {
	end := slices.Index(args, "--")
	concurrency := getenv("LOADWISE_CONCURRENCY")
	kept := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		option := args[index]
		isOption := end == -1 || index < end
		switch {
		case isOption && option == "--concurrency":
			concurrency = "missing"
			if index+1 < len(args) {
				index++
				concurrency = args[index]
			}
		case isOption && strings.HasPrefix(option, "--concurrency="):
			concurrency = strings.TrimPrefix(option, "--concurrency=")
		case isOption && option == "--all-findings":
			kept = append(kept, "--include-contextual")
		default:
			kept = append(kept, option)
		}
	}
	if concurrency != "" && !concurrencyValue.MatchString(concurrency) {
		return nil, errors.New("--concurrency must be off, auto or a positive whole number (got " + concurrency + ").")
	}
	return kept, nil
}
