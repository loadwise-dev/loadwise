package text

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

func pathFlavor(windows bool) nodepath.Flavor {
	if windows {
		return nodepath.Win32
	}
	return nodepath.Posix
}

// (?i) would also match U+017F and U+212A, which JavaScript's /i keeps apart from s and k.
var plainArgument = regexp.MustCompile(`^[A-Za-z0-9_./:-][A-Za-z0-9_./:@-]*$`)

// QuoteArgument is quoteArgument: copyable CLI arguments quoted for PowerShell on Windows and a POSIX shell
// elsewhere.
func QuoteArgument(argument string, windows bool) string {
	if plainArgument.MatchString(argument) {
		return argument
	}
	if !windows {
		return "'" + strings.ReplaceAll(argument, "'", `'\''`) + "'"
	}
	var escaped strings.Builder
	for _, character := range argument {
		// PowerShell also treats typographic single quotes as string delimiters.
		if character == '\'' || (character >= 0x2018 && character <= 0x201B) {
			escaped.WriteByte('\'')
		}
		escaped.WriteRune(character)
	}
	return "'" + escaped.String() + "'"
}

// OptionArguments is optionArguments: parseArgs treats a separate token starting with a dash as another option.
func OptionArguments(flag, value string) []string {
	if strings.HasPrefix(value, "-") {
		return []string{flag + "=" + value}
	}
	return []string{flag, value}
}
