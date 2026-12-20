package engine

import (
	"slices"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// replayCreateAnalyzer is createAnalyzer(modules)(program, sourceFile, policy) of lib/security/analyze.ts. The golden
// names each module's check functions by syntax kind; the replay finds the registered entries those names stand for.
func replayCreateAnalyzer(golden *fixtureGolden, layout *fixtureLayout) ([]*rule.Finding, error) {
	checks, err := securityModuleEntries(golden.Config.Checks, golden.RuleIDs)
	if err != nil {
		return nil, err
	}
	analyzer := &rule.Analyzer{Pillar: fixturePillars["sec"], AnalyzeFile: sec.AnalyzeWith(checks)}
	return replayAnalyzeFileWith(golden, layout, analyzer)
}

// securityModuleEntries is checksByKind(modules): the entries of each hook, module by module. A module's functions
// under one kind are a run of consecutive entries of the hook: one function of a rule file, or the table of an index
// module. An anonymous function ("") is an inline check, registered as `<module>#checks.<kind>`.
func securityModuleEntries(modules []map[string][]string, ruleIDs []string) (map[rule.Hook][]*rule.Entry, error) {
	if len(modules) == 0 {
		return nil, unsupported("the createAnalyzer golden lists no modules")
	}
	checks := map[rule.Hook][]*rule.Entry{}
	for _, module := range modules {
		kinds := make([]string, 0, len(module))
		for kind := range module {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		runs := map[string][][]*rule.Entry{}
		for _, kind := range kinds {
			hook, ok := sec.HookOfKindName(kind)
			if !ok {
				return nil, unsupported("the security module lists checks under %s, which the Go analyzer does not dispatch", kind)
			}
			found := entryRuns(rule.Entries(hook), kind, module[kind])
			if len(found) == 0 {
				return nil, unsupported("no registered security entries match the %s checks %v", kind, module[kind])
			}
			runs[kind] = found
		}
		resolved, err := chooseRuns(kinds, runs, ruleIDs)
		if err != nil {
			return nil, err
		}
		for _, kind := range kinds {
			hook, _ := sec.HookOfKindName(kind)
			checks[hook] = append(checks[hook], resolved[kind]...)
		}
	}
	return checks, nil
}

// entryRuns lists every run of consecutive entries whose functions are `functions`, in order.
func entryRuns(entries []*rule.Entry, kind string, functions []string) [][]*rule.Entry {
	var runs [][]*rule.Entry
	for start := 0; start+len(functions) <= len(entries); start++ {
		matches := true
		for offset, function := range functions {
			_, name, _ := strings.Cut(entries[start+offset].Name, "#")
			if function == "" {
				function = "checks." + kind
			}
			if name != function {
				matches = false
				break
			}
		}
		if matches {
			runs = append(runs, entries[start:start+len(functions)])
		}
	}
	return runs
}

// chooseRuns settles a kind with several matching runs: by the module files the module's settled kinds name, then
// by the rules the golden asked about.
func chooseRuns(kinds []string, runs map[string][][]*rule.Entry, ruleIDs []string) (map[string][]*rule.Entry, error) {
	resolved := map[string][]*rule.Entry{}
	settledFiles := map[string]bool{}
	for _, kind := range kinds {
		if len(runs[kind]) == 1 {
			resolved[kind] = runs[kind][0]
			for _, entry := range runs[kind][0] {
				settledFiles[moduleFile(entry)] = true
			}
		}
	}
	for _, kind := range kinds {
		if _, done := resolved[kind]; done {
			continue
		}
		candidates := runs[kind]
		if len(settledFiles) > 0 {
			candidates = keepRuns(candidates, func(run []*rule.Entry) bool {
				return !slices.ContainsFunc(run, func(entry *rule.Entry) bool { return !settledFiles[moduleFile(entry)] })
			})
		}
		if len(candidates) > 1 && len(ruleIDs) > 0 {
			candidates = keepRuns(candidates, func(run []*rule.Entry) bool {
				return slices.ContainsFunc(run, func(entry *rule.Entry) bool {
					return slices.ContainsFunc(entry.Rules, func(id string) bool { return slices.Contains(ruleIDs, id) })
				})
			})
		}
		if len(candidates) != 1 {
			return nil, unsupported("the %s checks of the security module match %d registered runs of entries", kind, len(candidates))
		}
		resolved[kind] = candidates[0]
	}
	return resolved, nil
}

// keepRuns narrows the runs to those `keep` accepts; a test that would leave none leaves them all.
func keepRuns(runs [][]*rule.Entry, keep func(run []*rule.Entry) bool) [][]*rule.Entry {
	var kept [][]*rule.Entry
	for _, run := range runs {
		if keep(run) {
			kept = append(kept, run)
		}
	}
	if len(kept) == 0 {
		return runs
	}
	return kept
}

// moduleFile is the module path of an entry name: the part before `#`.
func moduleFile(entry *rule.Entry) string {
	file, _, _ := strings.Cut(entry.Name, "#")
	return file
}
