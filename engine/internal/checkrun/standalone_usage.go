// The usage texts of the checkers.

package checkrun

import "github.com/loadwise-dev/loadwise/engine/internal/clihelp"

// standaloneUsage is what --help prints for each standalone checker.
var standaloneUsage = map[string]string{
	"perf":  clihelp.Text("perf"),
	"rel":   clihelp.Text("rel"),
	"a11y":  clihelp.Text("a11y"),
	"sec":   clihelp.Text("sec"),
	"maint": clihelp.Text("maint"),
}
