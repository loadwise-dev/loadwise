package rule

import "sort"

// Gap is an order-table name that no unit has registered an entry for.
type Gap struct {
	Hook Hook
	Name string
}

// Gaps lists, in table order, the names the analyzers' order tables hold that have no registered entry: the work
// that is left (`hello --gaps`). It reads the registry without checking it, so it works while Verify would fail.
func Gaps() []Gap {
	registryMutex.Lock()
	defer registryMutex.Unlock()
	pillars := make([]string, 0, len(analyzers))
	for pillar := range analyzers {
		pillars = append(pillars, pillar)
	}
	sort.Strings(pillars)
	var gaps []Gap
	for _, pillar := range pillars {
		analyzer := analyzers[pillar]
		hooks := make([]string, 0, len(analyzer.Order))
		for hook := range analyzer.Order {
			hooks = append(hooks, string(hook))
		}
		sort.Strings(hooks)
		for _, hookName := range hooks {
			hook := Hook(hookName)
			gaps = appendUnregistered(gaps, hook, analyzer.Order[hook])
		}
	}
	return gaps
}

// appendUnregistered adds a gap for each of the names that hook has no entry for.
func appendUnregistered(gaps []Gap, hook Hook, names []string) []Gap {
	for _, name := range names {
		if entries[hook][name] == nil {
			gaps = append(gaps, Gap{Hook: hook, Name: name})
		}
	}
	return gaps
}
