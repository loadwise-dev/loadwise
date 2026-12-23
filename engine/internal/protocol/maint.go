package protocol

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// MaintRequest carries the results of the callbacks that cannot cross the process boundary.
// Nil tables mean the corresponding callback was absent, even when an empty table would
// accept the same files. That distinction controls whole-project rules.
type MaintRequest struct {
	Root    string
	Policy  MaintPolicy
	Options struct {
		IndexIdentifiers bool
		// PreviewIdentifiers lets a read-only CLI preview request just the private-method name matches.
		PreviewIdentifiers bool
		MayEnableRule      map[string]bool
		InScope            map[string]bool
	}
	Languages map[string]string
	// HeaderLanguages overrides Languages for the `.h` files that are not C; "" is a language the scan does not read.
	HeaderLanguages map[string]string
	Polyglot        struct {
		Findings   []json.RawMessage
		Unparsable []model.UnparsableFile
	}
	Inventory      []string
	InventorySkips []model.SkippedFile
	// InventorySkippedLink reports whether the client's listing skipped a link. Older clients omit it,
	// and the engine then lists the tree itself to check Inventory.
	InventorySkippedLink *bool
	ChangedFiles         []string
	// WorkerLimit is the CLI's effective limit for a full scan. Zero keeps older clients serial.
	WorkerLimit int
}

type MaintPolicy struct {
	Exclude          []string
	Boundaries       []model.FolderBoundary
	Placement        []model.PlacementRule
	DeclarativeRules []model.DeclarativeImportRule
	Limits           model.AnalysisLimits
	LimitsFor        map[string]model.AnalysisLimits
	Ignored          map[string]bool
	IgnoredSubtrees  map[string]bool
	DataAccess       *struct {
		Modules             []string
		LocalPaths          []string
		AllowedPaths        []string
		TypescriptExecution model.TypescriptExecution
	}
}
