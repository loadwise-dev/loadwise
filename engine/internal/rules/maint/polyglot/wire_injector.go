package polyglot

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const wireInjectorReason = "Wire reads this function as a template: its parameters list the inputs of the generated function. Wire uses them by their types, not by their order, and rejects two inputs of the same type."

var wireInjectorConstraint = regexp.MustCompile(`(?m)^//(?:go:build|\s*\+build)\s+wireinject\s*$`)

// isWireInjector needs the build constraint that keeps the template out of the program and the call that Wire replaces.
func isWireInjector(before, after string) bool {
	body, _, _ := strings.Cut(after, "\nfunc ")
	return strings.Contains(body, "wire.Build(") && wireInjectorConstraint.MatchString(before)
}
