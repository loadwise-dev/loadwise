package checkrun

import (
	"os"
	"strings"
)

// lookupEnv tells an empty variable from an unset one when the check reads the process environment; a custom
// Options.Getenv treats "" as unset.
func (c *Context) lookupEnv(name string) (string, bool) {
	if c.Options.Getenv == nil {
		return os.LookupEnv(name)
	}
	value := c.Getenv(name)
	return value, value != ""
}

// asciiLower is what a JavaScript /i regular expression without the u flag folds: ASCII letters only.
func asciiLower(text string) string {
	return strings.Map(func(character rune) rune {
		if 'A' <= character && character <= 'Z' {
			return character + 'a' - 'A'
		}
		return character
	}, text)
}
