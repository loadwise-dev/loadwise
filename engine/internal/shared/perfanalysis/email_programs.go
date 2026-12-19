// Port of lib/performance/analysis/email-programs.ts.
package perfanalysis

import (
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// EmailRouteUse is one `[file, route]` pair; Route is nil for `undefined`.
type EmailRouteUse struct {
	File  string
	Route *string
}

// EmailProgramSet is the object emailPrograms() returns.
type EmailProgramSet struct {
	// routes maps fileKey(file) to the route; a nil value is `undefined`. Insertion ordered.
	routes *jskit.Map[string, *string]
}

// EmailPrograms creates the tracker.
func EmailPrograms() *EmailProgramSet {
	return &EmailProgramSet{routes: jskit.NewMap[string, *string]()}
}

func sameRoute(left *string, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func (set *EmailProgramSet) addRoute(file string, route *string) {
	key := system.FileKey(file)
	known, has := set.routes.Get(key)
	if has && !sameRoute(known, route) {
		set.routes.Set(key, nil)
		return
	}
	set.routes.Set(key, route)
}

// Record is `record(program)`.
func (set *EmailProgramSet) Record(program *compiler.Program) {
	collections.RecordEmailUses(program, set.addRoute)
}

// AddRoutes adds the uses a worker thread recorded for one program, in the order it found them.
func (set *EmailProgramSet) AddRoutes(uses []EmailRouteUse) {
	for _, use := range uses {
		set.addRoute(use.File, use.Route)
	}
}

// Clear is `clear(findings)`.
func (set *EmailProgramSet) Clear(findings []*rule.Finding) {
	for _, finding := range findings {
		if finding.String("contextualReason") != collections.StaticEmailContext {
			continue
		}
		file := finding.File()
		if file == "" {
			finding.Delete("contextualReason")
			continue
		}
		route, _ := set.routes.Get(system.FileKey(file))
		if route == nil || *route == "" {
			finding.Delete("contextualReason")
		}
	}
}
