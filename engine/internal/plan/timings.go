package plan

import (
	"fmt"
	"time"
)

// PlanTimings is where a Build spent its time. The maint listing and polyglot hook run beside discovery, so the
// phases can add up to more than Total.
type PlanTimings struct {
	// Config is parsing the command line and loading the settings.
	Config time.Duration
	// Listing is the file listings of discovery and of the maint inventory.
	Listing time.Duration
	// Discovery is workspace.Discover without its listings.
	Discovery time.Duration
	// TSConfig is parsing the project configs of the source scan.
	TSConfig time.Duration
	// RootOwners is building the root ownership of the scan entries and asking it about each input.
	RootOwners time.Duration
	// Stats is listing the folders of the roots and statting the roots no listing answered.
	Stats time.Duration
	// FactFiles is reading the inputs of over-budget configs for project-wide facts.
	FactFiles time.Duration
	// Batching is selecting component scripts and planning batches, without Stats, FactFiles and RootOwners.
	Batching time.Duration
	// Polyglot is the maint request's Polyglot hook.
	Polyglot time.Duration
	// Marshal is writing the requests.
	Marshal time.Duration
	Total   time.Duration
}

func (timings PlanTimings) String() string {
	return fmt.Sprintf("config %v, listing %v, discovery %v, tsconfig %v, root owners %v, stats %v, fact files %v, batching %v, polyglot %v, marshal %v, total %v",
		timings.Config, timings.Listing, timings.Discovery, timings.TSConfig, timings.RootOwners, timings.Stats,
		timings.FactFiles, timings.Batching, timings.Polyglot, timings.Marshal, timings.Total)
}
