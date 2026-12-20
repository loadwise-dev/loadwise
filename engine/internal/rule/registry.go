// Package rule is what a ported rule sees: the entry it registers, the context it runs in, the findings it builds
// and the per-file, per-program and per-scan state that replaces the TypeScript engine's module-level caches.
package rule

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Hook names one dispatch point of one analyzer, such as "perf.call" (every call expression of the performance
// analyzer) or "rel.file" (once per file of the reliability analyzer). The analyzer package lists its hooks.
type Hook string

// Entry is one function the TypeScript analyzer calls, ported. Name is the position it takes in the analyzer's order
// table, which keeps the call order of the TypeScript dispatch.
type Entry struct {
	Hook Hook
	Name string
	// Unit is the porting unit that owns the entry (go-port-inventory.json), which the parity harness filters on.
	Unit string
	// Rules lists every rule id the entry can report.
	Rules []string
	// Guard, when set, runs once per file before the first call; false skips the entry for that file. It ports the
	// per-file conditions of the TypeScript dispatch (`if (checkDrizzle) ...`).
	Guard func(context *Context) bool
	// Node handles one node of a node hook.
	Node func(context *Context, node *ast.Node)
	// File handles a file hook.
	File func(context *Context)
	// Standalone entries read syntax only and also run on files no program holds; Program and Checker are nil there.
	Standalone bool
	// Direct, when set, replays a test that calls the TypeScript function itself with arguments the analyzer derives
	// on its own: arguments holds what the fixture recorded of them (supportsErrorOptions, hasProgram, ...). The
	// context has no Program and no Checker when the test passed no checker, and its Scan belongs to that one replay.
	// Only the fixture runner calls it; an entry without it is replayed through File when the test passed nothing
	// but the file and a checker.
	Direct func(context *Context, arguments map[string]json.RawMessage)
}

// Analyzer is one of the scan's analyzers (lib/<checker>/analyze.ts analyzeFile).
type Analyzer struct {
	// Pillar is the name the scan request uses: performance, reliability, security or accessibility.
	Pillar string
	// AnalyzeFile runs the analyzer's entries on the context's file. Findings are left in the context.
	AnalyzeFile func(context *Context)
	// Order lists, per hook, the entry names in the order the TypeScript analyzer calls them.
	Order map[Hook][]string
	// Accepts reports whether the analyzer's walk calls the entries of a node hook on the node. The fixture runner
	// replays a test that calls one rule function on every such node with it. Nil when the analyzer has no node hooks.
	Accepts func(hook Hook, node *ast.Node) bool
	// TakeModelUsage is the `modelUsage: takeModelUsage()` of a program job's outcome: what the analyzer recorded
	// about `security.models` declarations since the last call, as ModelUsage entries. Nil for analyzers that record
	// none.
	TakeModelUsage func() []json.RawMessage
}

var (
	registryMutex sync.Mutex
	entries       = map[Hook]map[string]*Entry{}
	analyzers     = map[string]*Analyzer{}
	ordered       map[Hook][]*Entry
)

// Register adds entries. Call it from the init function of the package that ports them.
func Register(added ...Entry) {
	registryMutex.Lock()
	defer registryMutex.Unlock()
	for index := range added {
		entry := &added[index]
		if entry.Hook == "" || entry.Name == "" || entry.Unit == "" || (entry.Node == nil) == (entry.File == nil) {
			panic(fmt.Sprintf("rule.Register: entry %q on %q needs a hook, a name, a unit and exactly one of Node and File", entry.Name, entry.Hook))
		}
		byName := entries[entry.Hook]
		if byName == nil {
			byName = map[string]*Entry{}
			entries[entry.Hook] = byName
		}
		if existing := byName[entry.Name]; existing != nil {
			// A template port gives way to the unit that owns the rule, whichever package initializes first.
			if isTemplateUnit(existing.Unit) == isTemplateUnit(entry.Unit) {
				panic(fmt.Sprintf("rule.Register: %q is registered twice on %q", entry.Name, entry.Hook))
			}
			if isTemplateUnit(entry.Unit) {
				continue
			}
		}
		byName[entry.Name] = entry
	}
	ordered = nil
}

// templateUnitPrefix marks the units of the template ports, which were written before the inventory's unit split.
const templateUnitPrefix = "T-"

func isTemplateUnit(unit string) bool {
	return strings.HasPrefix(unit, templateUnitPrefix)
}

// RegisterAnalyzer adds an analyzer. Call it from the analyzer package's init function.
func RegisterAnalyzer(analyzer Analyzer) {
	registryMutex.Lock()
	defer registryMutex.Unlock()
	if analyzers[analyzer.Pillar] != nil {
		panic("rule.RegisterAnalyzer: " + analyzer.Pillar + " is registered twice")
	}
	analyzers[analyzer.Pillar] = &analyzer
	ordered = nil
}

func AnalyzerFor(pillar string) *Analyzer {
	registryMutex.Lock()
	defer registryMutex.Unlock()
	return analyzers[pillar]
}

// Verify orders every hook's entries by its analyzer's table and fails on an entry no table lists: such an entry
// would never run, or would run in an order the TypeScript engine does not have.
func Verify() error {
	registryMutex.Lock()
	defer registryMutex.Unlock()
	// Concurrent scans may already be reading this table without the lock.
	if ordered != nil {
		return nil
	}
	result := map[Hook][]*Entry{}
	listed := map[Hook]map[string]bool{}
	for _, analyzer := range analyzers {
		for hook, names := range analyzer.Order {
			listed[hook] = map[string]bool{}
			for _, name := range names {
				if listed[hook][name] {
					return fmt.Errorf("the order table of %q lists %q twice", hook, name)
				}
				listed[hook][name] = true
				if entry := entries[hook][name]; entry != nil {
					result[hook] = append(result[hook], entry)
				}
			}
		}
	}
	for hook, byName := range entries {
		for name := range byName {
			if !listed[hook][name] {
				return fmt.Errorf("entry %q is registered on %q, but no analyzer's order table lists it there", name, hook)
			}
		}
	}
	ordered = result
	return nil
}

// Entries returns the registered entries of a hook in dispatch order. Verify must have succeeded, and nothing may
// register afterwards: the table is read without a lock on the hot path.
func Entries(hook Hook) []*Entry {
	return ordered[hook]
}

// PortedRules lists every rule id some registered entry reports, sorted.
func PortedRules() []string {
	registryMutex.Lock()
	defer registryMutex.Unlock()
	seen := map[string]bool{}
	for _, byName := range entries {
		for _, entry := range byName {
			for _, ruleID := range entry.Rules {
				seen[ruleID] = true
			}
		}
	}
	directMutex.Lock()
	for _, direct := range directs {
		for _, ruleID := range direct.Rules {
			seen[ruleID] = true
		}
	}
	directMutex.Unlock()
	rules := make([]string, 0, len(seen))
	for ruleID := range seen {
		rules = append(rules, ruleID)
	}
	sort.Strings(rules)
	return rules
}

// PortedUnits maps every registered unit to the rule ids its entries report, sorted.
func PortedUnits() map[string][]string {
	registryMutex.Lock()
	defer registryMutex.Unlock()
	units := map[string]map[string]bool{}
	for _, byName := range entries {
		for _, entry := range byName {
			if units[entry.Unit] == nil {
				units[entry.Unit] = map[string]bool{}
			}
			for _, ruleID := range entry.Rules {
				units[entry.Unit][ruleID] = true
			}
		}
	}
	directMutex.Lock()
	for _, direct := range directs {
		if len(direct.Rules) == 0 {
			continue
		}
		if units[direct.Unit] == nil {
			units[direct.Unit] = map[string]bool{}
		}
		for _, ruleID := range direct.Rules {
			units[direct.Unit][ruleID] = true
		}
	}
	directMutex.Unlock()
	result := map[string][]string{}
	for unit, rules := range units {
		for ruleID := range rules {
			result[unit] = append(result[unit], ruleID)
		}
		sort.Strings(result[unit])
	}
	return result
}
