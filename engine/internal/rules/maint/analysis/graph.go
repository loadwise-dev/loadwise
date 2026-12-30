package analysis

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

type graphEdge struct {
	from           int
	to             int
	line           int
	column         int
	nestForwardRef bool
	typesOnly      bool
}

type boundaryRule struct {
	from     string
	disallow []string
}

// GraphInput is the argument object of checkGraph. Boundaries and ConstEnums are optional: nil means the TS default
// (an empty list, an empty map).
type GraphInput struct {
	Files      []string
	Edges      []model.ModuleEdge
	Boundaries []model.FolderBoundary
	ConstEnums model.ConstEnumExports
	// GeneratedBarrel moves a finding off an index that a generator writes; nil leaves every cycle as found.
	GeneratedBarrel func(file string) bool
}

var twinExtensions = map[string][]string{".ts": {".js"}, ".tsx": {".jsx", ".js"}, ".mts": {".mjs"}, ".cts": {".cjs"}}

func directory(value string) string {
	// path.Clean agrees with path.posix.normalize except for a trailing slash, which is removed below anyway.
	normalized := path.Clean(system.NormalizeSlashes(value))
	if normalized == "/" {
		return normalized
	}
	normalized = strings.TrimSuffix(normalized, "/")
	if normalized == "" {
		return "."
	}
	return normalized
}

func within(file string, folder string) bool {
	return folder == "." || file == folder || strings.HasPrefix(file, folder+"/")
}

// CrossesBoundary is crossesBoundary: whether a boundary rule forbids the dependency of from on to.
func CrossesBoundary(boundaries []model.FolderBoundary, from string, to string) bool {
	for _, boundary := range boundaries {
		if !within(from, directory(boundary.From)) {
			continue
		}
		for _, folder := range boundary.Disallow {
			if within(to, directory(folder)) {
				return true
			}
		}
	}
	return false
}

type componentFrame struct {
	id   int
	next int
}

// Kosaraju's two passes use explicit stacks so long import chains never consume the JS call stack.
func components(adjacency [][]*graphEdge) ([]int, []int) {
	count := len(adjacency)
	visited := make([]bool, count)
	incoming := make([]int, count)
	edgeCount := 0
	finished := make([]int, 0, count)
	var stack []componentFrame
	for start := 0; start < count; start++ {
		if visited[start] {
			continue
		}
		stack = append(stack, componentFrame{id: start})
		visited[start] = true
		for len(stack) > 0 {
			current := &stack[len(stack)-1]
			if current.next == len(adjacency[current.id]) {
				finished = append(finished, current.id)
				stack = stack[:len(stack)-1]
				continue
			}
			target := adjacency[current.id][current.next].to
			current.next++
			incoming[target]++
			edgeCount++
			if !visited[target] {
				visited[target] = true
				stack = append(stack, componentFrame{id: target})
			}
		}
	}

	reverse := importersOf(adjacency, incoming, edgeCount)
	component := incoming // The reverse lists have consumed the counts, so reuse their storage.
	for index := range component {
		component[index] = -1
	}
	sizes := make([]int, 0, count)
	for len(finished) > 0 {
		root := finished[len(finished)-1]
		finished = finished[:len(finished)-1]
		if component[root] != -1 {
			continue
		}
		sizes = append(sizes, markComponent(root, len(sizes), reverse, component))
	}
	return component, sizes
}

func markComponent(root int, index int, reverse [][]int, component []int) int {
	stack := []int{root}
	component[root] = index
	size := 0
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		size++
		for _, previous := range reverse[current] {
			if component[previous] != -1 {
				continue
			}
			component[previous] = index
			stack = append(stack, previous)
		}
	}
	return size
}

func shortestCycle(start int, singleton bool, adjacency [][]*graphEdge, component []int, incoming []*graphEdge) []*graphEdge {
	// One shortest real cycle through the first filename in this component.
	queue := []int{start}
	index := component[start]
	var last *graphEdge
	for head := 0; head < len(queue) && last == nil; head++ {
		for _, edge := range adjacency[queue[head]] {
			if component[edge.to] != index || (!singleton && edge.from == edge.to) {
				continue
			}
			if edge.to == start {
				last = edge
				break
			}
			if incoming[edge.to] != nil {
				continue
			}
			incoming[edge.to] = edge
			queue = append(queue, edge.to)
		}
	}
	if last == nil {
		return []*graphEdge{}
	}
	cycle := []*graphEdge{last}
	for edge := last; edge.from != start; {
		previous := incoming[edge.from]
		if previous == nil {
			break
		}
		cycle = append(cycle, previous)
		edge = previous
	}
	for left, right := 0, len(cycle)-1; left < right; left, right = left+1, right-1 {
		cycle[left], cycle[right] = cycle[right], cycle[left]
	}
	return cycle
}

// cycleDiagnostics reports one cycle per component of adjacency, and which files are in one. It leaves out the components
// with a file in known. every also has the imports that adjacency leaves out.
func cycleDiagnostics(names []string, adjacency, every [][]*graphEdge, known []bool, isBarrel func(string) bool) ([]model.LocatedFinding, []bool) {
	component, sizes := components(adjacency)
	mixed := make([]bool, len(sizes))
	markComponentsWithEagerEdges(every, component, mixed)
	reported := make([]bool, len(sizes))
	for node, isKnown := range known {
		if isKnown {
			reported[component[node]] = true
		}
	}
	cyclic := make([]bool, len(names))
	incoming := make([]*graphEdge, len(names))
	findings := []model.LocatedFinding{}
	for start := 0; start < len(names); start++ {
		index := component[start]
		cyclic[start] = sizes[index] > 1 || hasSelfEdge(adjacency[start], start)
		if reported[index] {
			continue
		}
		reported[index] = true
		if !cyclic[start] {
			continue
		}
		cycle := authoredFirst(shortestCycle(start, sizes[index] == 1, adjacency, component, incoming), names, isBarrel)
		locations := make([]*rule.Object, len(cycle))
		route := []string{names[start]}
		if len(cycle) > 0 {
			route[0] = names[cycle[0].from]
		}
		for position, edge := range cycle {
			locations[position] = rule.NewObject().Set("file", names[edge.from]).Set("line", edge.line).Set("column", edge.column)
			route = append(route, names[edge.to])
		}
		finding := rule.EmptyFinding()
		if len(locations) > 0 {
			finding.Assign(locations[0])
		}
		related := []any{}
		for _, location := range locations[min(1, len(locations)):] {
			related = append(related, location)
		}
		finding.Set("ruleId", "dependency-cycle").
			Set("message", "Dependency cycle: "+strings.Join(route, " → ")+
				". Modules in a cycle cannot be loaded, tested or changed independently. "+cycleAdvice(names, cycle)).
			Set("related", related)
		if sizes[index] > 1 && !mixed[index] {
			finding.Set("contextualReason", "Every internal dependency in this component is a Nest module imported solely for a forwardRef callback.")
		}
		findings = append(findings, finding)
	}
	return findings, cyclic
}

func hasSelfEdge(edges []*graphEdge, node int) bool {
	for _, edge := range edges {
		if edge.to == node {
			return true
		}
	}
	return false
}

func markComponentsWithEagerEdges(adjacency [][]*graphEdge, component []int, mixed []bool) {
	for _, neighbors := range adjacency {
		for _, edge := range neighbors {
			if !edge.nestForwardRef && component[edge.from] == component[edge.to] {
				mixed[component[edge.from]] = true
			}
		}
	}
}

// tsc inlines const enum members and drops an import that reads nothing else, so such an import
// cannot close a cycle.
func inlinedConstEnumImport(edge model.ModuleEdge, constEnumSets map[string]map[string]bool) bool {
	constEnumNames := edge.ConstEnumNames
	exported, hasExported := constEnumSets[edge.To]
	if constEnumNames == nil || !hasExported {
		return false
	}
	for _, name := range constEnumNames {
		if !exported[name] {
			return false
		}
	}
	return true
}

// restrictedFolders lists, per file, the folders the boundary rules forbid it to import from.
// The restricted folders of a file are only ever tested for membership, so the duplicates the TS set drops stay.
func restrictedFolders(names []string, rules []boundaryRule) [][]string {
	if len(rules) == 0 {
		return [][]string{}
	}
	restrictions := make([][]string, len(names))
	for index, name := range names {
		for _, boundary := range rules {
			if within(name, boundary.from) {
				restrictions[index] = append(restrictions[index], boundary.disallow...)
			}
		}
	}
	return restrictions
}

func selfImportingFiles(edges []model.ModuleEdge) map[string]bool {
	files := map[string]bool{}
	for _, edge := range edges {
		if edge.From == edge.To {
			files[edge.From] = true
		}
	}
	return files
}

// writtenTwin is the file a module means when its import seems to name itself. TypeScript reads `./name.js` in
// `name.ts` as the source file, but a bundler and Node load the JavaScript file of that name when one exists.
// A twin that imports itself is taken for the compiled copy of a real self-import, which stays reported.
func writtenTwin(ids map[string]int, selfImporting map[string]bool, file string) int {
	stem := strings.TrimSuffix(file, path.Ext(file))
	for _, extension := range twinExtensions[path.Ext(file)] {
		if twin, found := ids[stem+extension]; found && !selfImporting[stem+extension] {
			return twin
		}
	}
	return ids[file]
}

// CheckGraph reports dependency cycles and folder-boundary violations.
func CheckGraph(input GraphInput) []model.LocatedFinding {
	if len(input.Files) == 0 || len(input.Edges) == 0 {
		return []model.LocatedFinding{}
	}
	names := slices.Clone(input.Files)
	jskit.SortStrings(names)
	names = slices.Compact(names)
	ids := make(map[string]int, len(names))
	for index, name := range names {
		ids[name] = index
	}
	adjacency := make([][]*graphEdge, len(names))
	constEnumSets := map[string]map[string]bool{}
	if input.ConstEnums != nil {
		input.ConstEnums.Each(func(file string, members []string) {
			if len(members) > 0 {
				set := map[string]bool{}
				for _, member := range members {
					set[member] = true
				}
				constEnumSets[file] = set
			}
		})
	}
	rules := make([]boundaryRule, len(input.Boundaries))
	for index, boundary := range input.Boundaries {
		disallow := make([]string, len(boundary.Disallow))
		for position, folder := range boundary.Disallow {
			disallow[position] = directory(folder)
		}
		rules[index] = boundaryRule{from: directory(boundary.From), disallow: disallow}
	}
	restrictions := restrictedFolders(names, rules)
	selfImporting := selfImportingFiles(input.Edges)
	findings := []model.LocatedFinding{}
	for _, edge := range input.Edges {
		from, hasFrom := ids[edge.From]
		to, hasTo := ids[edge.To]
		if !hasFrom || !hasTo {
			continue
		}
		if from == to {
			to = writtenTwin(ids, selfImporting, edge.To)
		}
		if edge.Kind != model.ImportKindDeferred && !inlinedConstEnumImport(edge, constEnumSets) {
			adjacency[from] = append(adjacency[from], &graphEdge{from: from, to: to, line: edge.Line, column: edge.Column, nestForwardRef: edge.NestForwardRef, typesOnly: edge.TypesOnly})
		}
		if from < len(restrictions) && crossesRestriction(restrictions[from], edge.To) {
			findings = append(findings, rule.NewFinding(edge.From, edge.Line, edge.Column, "folder-boundary",
				"Declared folder boundary prohibits this dependency on "+edge.To+
					". Importing across the boundary couples the layers the policy keeps apart. Remove the import and let a layer allowed to use both call them, passing the result in as an argument."))
		}
	}
	for _, neighbors := range adjacency {
		jskit.SortStable(neighbors, func(left, right *graphEdge) int {
			if left.to != right.to {
				return left.to - right.to
			}
			if left.line != right.line {
				return left.line - right.line
			}
			return left.column - right.column
		})
	}
	findings = append(findings, allCycleDiagnostics(names, adjacency, input.GeneratedBarrel)...)
	jskit.SortStable(findings, func(left, right model.LocatedFinding) int {
		if difference := ids[left.File()] - ids[right.File()]; difference != 0 {
			return difference
		}
		// A cycle without a located edge has no line or column: the subtraction is NaN in JavaScript and falls through.
		if hasLocation(left) && hasLocation(right) {
			if difference := left.Line() - right.Line(); difference != 0 {
				return difference
			}
			if difference := left.Column() - right.Column(); difference != 0 {
				return difference
			}
		}
		return jskit.CompareStrings(left.RuleID(), right.RuleID())
	})
	return findings
}

func hasLocation(finding model.LocatedFinding) bool {
	_, hasLine := finding.Get("line")
	return hasLine
}

func crossesRestriction(folders []string, file string) bool {
	for _, folder := range folders {
		if within(file, folder) {
			return true
		}
	}
	return false
}
