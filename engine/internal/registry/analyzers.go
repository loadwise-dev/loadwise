// Package registry links every analyzer and every ported unit into the binary. Each unit has its own file here,
// unit_<name>.go, holding one blank import, so two agents never edit the same file. Building with
// `-tags "lwonly lwonly_<name>"` links only that unit (and the packages it imports), which keeps one unit's build
// independent of another unit's unfinished code.
package registry

import (
	_ "github.com/microsoft/typescript-go/loadwise/internal/analyzers/a11y"
	_ "github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	_ "github.com/microsoft/typescript-go/loadwise/internal/analyzers/rel"
	_ "github.com/microsoft/typescript-go/loadwise/internal/analyzers/sec"
)
