package finish

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

// Findings returns report.findings.
func Findings(report *jsv.Object) []*jsv.Object { return objects(report.Get("findings")) }

// SetFindings assigns report.findings, keeping the key's position.
func SetFindings(report *jsv.Object, findings []*jsv.Object) {
	items := make([]any, len(findings))
	for index, finding := range findings {
		items[index] = finding
	}
	report.Set("findings", items)
}

// UniquePostgresLookups keeps the original ORM ID when both rules describe
// one postgres.js tag. Run after rule and ID selection. Rule-specific IDs,
// dismissal groups, wording and examples may differ, never evidence or a proposed edit.
func UniquePostgresLookups(findings []*jsv.Object) []*jsv.Object {
	return uniquePerformanceReports(findings, false)
}

func uniquePerformanceReports(findings []*jsv.Object, groupServices bool) []*jsv.Object {
	if len(findings) < 2 {
		return findings
	}
	key := func(finding *jsv.Object, prefix string) string {
		line, _ := finding.Int("line")
		column, _ := finding.Int("column")
		if finding.Str("file") == "" || line <= 0 || column <= 0 ||
			!strings.HasPrefix(finding.Str("message"), prefix) ||
			finding.Str("level") != "" || jsv.Truthy(finding.Get("fix")) {
			return ""
		}
		evidence := finding.Clone()
		for _, field := range []string{"id", "ruleId", "dismissalOccurrence", "message", "example"} {
			evidence.Delete(field)
		}
		return jsv.MustStringify(evidence, 0)
	}
	ormSites := make(map[string]bool)
	serviceQueries := 0
	for _, finding := range findings {
		switch finding.Str("ruleId") {
		case "orm-query-in-loop":
			if site := key(finding, "This postgres.js query can run one database operation per item"); site != "" {
				ormSites[site] = true
			}
		case "unbounded-list-query":
			if groupServices && serviceQueryPlan(finding) != nil {
				serviceQueries++
			}
		}
	}
	if serviceQueries > 1 {
		findings = uniqueServiceQueries(findings)
	}
	if len(ormSites) == 0 {
		return findings
	}
	return slices.DeleteFunc(slices.Clone(findings), func(finding *jsv.Object) bool {
		return finding.Str("ruleId") == "pg-query-in-loop" &&
			ormSites[key(finding, "This postgres.js lookup can run once per iteration.")]
	})
}

func serviceQueryPlan(finding *jsv.Object) *jsv.Object {
	value, _ := finding.GetSymbol(model.ServiceQueryPlan)
	plan, _ := value.(*jsv.Object)
	return plan
}

// Independent programs may return the same service query through different
// callers. Keep the named witness with its original ID, after selection.
func uniqueServiceQueries(findings []*jsv.Object) []*jsv.Object {
	var unique []*jsv.Object
	forEachServicePair(findings, func(_, anonymous int) {
		if unique == nil {
			unique = slices.Clone(findings)
		}
		unique[anonymous] = nil
	})
	if unique == nil {
		return findings
	}
	return slices.DeleteFunc(unique, func(finding *jsv.Object) bool { return finding == nil })
}

func forEachServicePair(findings []*jsv.Object, visit func(named, anonymous int)) {
	if len(findings) < 2 {
		return
	}
	type witnesses struct{ named, anonymous, namedIndex, anonymousIndex int }
	groups := make(map[string]witnesses)
	for index, finding := range findings {
		plan := serviceQueryPlan(finding)
		if plan == nil || finding.Str("ruleId") != "unbounded-list-query" || finding.Str("level") != "" {
			continue
		}
		site, _ := plan.Array("site")
		named, ok := plan.Bool("named")
		if !ok || len(site) != 3 {
			continue
		}
		// Compare every public property including the location, tags and repair.
		// The operation and span stand in for the caller-specific description.
		evidence := finding.Clone()
		evidence.Delete("id")
		evidence.Set("message", site)
		key := jsv.MustStringify(evidence, 0)
		group := groups[key]
		if named {
			group.named++
			group.namedIndex = index
		} else {
			group.anonymous++
			group.anonymousIndex = index
		}
		groups[key] = group
	}
	for _, group := range groups {
		if group.named == 1 && group.anonymous == 1 {
			visit(group.namedIndex, group.anonymousIndex)
		}
	}
}

func isPoolBoundary(finding *jsv.Object) bool {
	return finding.Str("ruleId") == "pg-transaction-on-pool"
}

// UniquePoolTransactions prefers the first active boundary, falling back to
// the first contextual one. Run after line and ID selection so a COMMIT alone still reports.
// Without a shared edit, separate statements may belong to different transactions.
func UniquePoolTransactions(findings []*jsv.Object) []*jsv.Object {
	return uniquePoolTransactions(findings, false)
}

func uniquePoolTransactions(findings []*jsv.Object, editor bool) []*jsv.Object {
	if len(findings) < 2 {
		return findings
	}
	type repair struct{ file, changes string }
	seen := make(map[repair]int)
	var unique []*jsv.Object
	for index, finding := range findings {
		if !isPoolBoundary(finding) {
			continue
		}
		fix := finding.Object("fix")
		if fix == nil {
			continue
		}
		changes, _ := fix.Array("changes")
		if len(changes) == 0 {
			continue
		}
		key := repair{finding.Str("file"), jsv.MustStringify(changes, 0)}
		previous, found := seen[key]
		if !found {
			seen[key] = index
			continue
		}
		if unique == nil {
			unique = slices.Clone(findings)
		}
		if jsv.Truthy(findings[previous].Get("contextualReason")) && !jsv.Truthy(finding.Get("contextualReason")) {
			seen[key] = index
			unique[previous] = nil
		} else {
			unique[index] = nil
			// A contextual boundary can be present solely to compare repairs.
			if editor && !jsv.Truthy(finding.Get("contextualReason")) {
				primary := findings[previous]
				related, _ := primary.Array("related")
				primary.Set("related", append(related, jsv.NewObject(
					jsv.Member{Key: "file", Value: finding.Get("file")},
					jsv.Member{Key: "line", Value: finding.Get("line")},
					jsv.Member{Key: "column", Value: finding.Get("column")},
				)))
			}
		}
	}
	if unique == nil {
		return findings
	}
	return slices.DeleteFunc(unique, func(finding *jsv.Object) bool { return finding == nil })
}

// SelectOptions are the PrintValues selectFindings reads.
type SelectOptions struct {
	// Changed-line filters and baselines may remove the source declaration.
	Filtered bool
	// Scope hidden findings too, before they disappear from the list filtered for display.
	filterContextual func([]*jsv.Object) []*jsv.Object
	// Retain scoped transaction boundaries until we can compare repairs with the visible sites.
	hiddenPool                *[]*jsv.Object
	groupHiddenServiceQueries bool
	// Pillar is values.sourcePillar ?? 'performance' (always "security" for the security report).
	Pillar   string
	Settings *Settings
	// Ignore is values.ignore: the --ignore rule ids.
	Ignore []string
	// IncludeContextual is values['include-contextual']; nil for undefined, which skips the contextual selection.
	IncludeContextual *bool
	// MinImpact is values['min-impact'], "" for undefined.
	MinImpact string
}

var testWriteRules = map[string]bool{"prisma-dependent-writes": true, "drizzle-unfiltered-write": true, "orm-unfiltered-write": true}

var projectRootMarkers = []string{"package.json", "tsconfig.json", "jsconfig.json", ".git"}

// testWriteClassifier is review-context createTestWriteClassifier: a write rule's finding in a test source gets a
// contextual reason.
func (e *Env) testWriteClassifier() func(file, ruleID string) string {
	roots := map[string]string{}
	var projectRoot func(directory string) string
	projectRoot = func(directory string) string {
		if root, ok := roots[directory]; ok {
			return root
		}
		root := ""
		parent := e.Path.Dirname(directory)
		if slices.ContainsFunc(projectRootMarkers, func(name string) bool { return e.exists(e.Path.Join(directory, name)) }) {
			root = directory
		} else if parent != directory && !e.isTempRoot(directory) {
			root = projectRoot(parent)
		}
		roots[directory] = root
		return root
	}
	relatives := map[string]string{}
	return func(file, ruleID string) string {
		if !testWriteRules[ruleID] {
			return ""
		}
		relative, ok := relatives[file]
		if !ok {
			absolute := e.Resolve(file)
			if root := projectRoot(e.Path.Dirname(absolute)); root != "" {
				relative = e.Path.Relative(e.Cwd, root, absolute)
			} else {
				relative = e.Path.Basename(absolute)
			}
			relatives[file] = relative
		}
		if sharedmisc.TestPathKindInProject(e.FS, relative, nil) != sharedmisc.TestPathNone {
			return "Write in a test source. Verify fixture setup or cleanup semantics."
		}
		return ""
	}
}

// Hidden findings leave the report before the visible findings receive their impact levels.
func contextualImpact(finding *jsv.Object, securityFile bool) jsv.Value {
	level := finding.Get("impactLevel")
	if securityFile {
		if jsv.Nullish(level) {
			return ImpactByRule("security")[finding.Str("ruleId")]
		}
		return level
	}
	if registered, ok := watchImpactByRule()[finding.Str("ruleId")]; ok {
		return registered
	}
	return level
}

// selectCommon is the part of both selectFindings: skipped rules, settings, --ignore and the contextual selection.
// securityFile makes a finding without a file classify as the empty path instead of being skipped.
func (e *Env) selectCommon(report *jsv.Object, skipped SkippedRules, options SelectOptions, securityFile bool) {
	if e.Dismissals != nil {
		e.Dismissals.Apply(Findings(report), e.Cwd)
	}
	skipped.Drop(report, options.Pillar)
	findings := Findings(report)
	if options.Settings != nil {
		findings = options.Settings.Apply(findings, e.Cwd)
	}
	findings = slices.DeleteFunc(findings, func(finding *jsv.Object) bool {
		return slices.Contains(options.Ignore, finding.Str("ruleId"))
	})
	if options.IncludeContextual != nil {
		classify := e.testWriteClassifier()
		if options.Pillar == "performance" && !options.Filtered {
			e.linkDrizzleIndexes(findings, classify)
		}
		contextualCount := 0
		hiddenPerformance := options.Pillar == "performance" && !*options.IncludeContextual
		minImpact := ImpactRank(options.MinImpact)
		var contextual []*jsv.Object
		findings = slices.DeleteFunc(findings, func(finding *jsv.Object) bool {
			reason := finding.Get("contextualReason")
			if !jsv.Truthy(reason) {
				file := finding.Get("file")
				switch {
				case !jsv.IsUndefined(file):
					reason = classify(JSString(file), finding.Str("ruleId"))
				case securityFile:
					reason = classify("", finding.Str("ruleId"))
				default:
					reason = ""
				}
			}
			if !jsv.Truthy(reason) {
				return false
			}
			finding.Set("contextualReason", reason)
			WithdrawConfirmation(finding)
			if options.MinImpact == "" || ImpactRank(contextualImpact(finding, securityFile)) >= minImpact {
				contextualCount++
				if options.filterContextual != nil || (hiddenPerformance && strings.HasPrefix(finding.Str("message"), "This postgres.js ")) ||
					(hiddenPerformance && options.groupHiddenServiceQueries && serviceQueryPlan(finding) != nil) ||
					(options.hiddenPool != nil && isPoolBoundary(finding)) {
					contextual = append(contextual, finding)
				}
			}
			return !*options.IncludeContextual
		})
		if len(contextual) > 0 {
			if options.filterContextual != nil {
				contextual = options.filterContextual(contextual)
				contextualCount = len(contextual)
			}
			if options.hiddenPool != nil {
				*options.hiddenPool = slices.DeleteFunc(contextual, func(finding *jsv.Object) bool {
					return !isPoolBoundary(finding)
				})
			}
			if hiddenPerformance {
				unique := uniquePerformanceReports(contextual, options.groupHiddenServiceQueries)
				contextualCount -= len(contextual) - len(unique)
			}
		}
		if contextualCount > 0 {
			report.Set("contextualFindingCount", float64(contextualCount))
		}
	}
	SetFindings(report, findings)
}

// SelectSourceFindings is performance/cli/cli-output selectFindings, for the performance, reliability and
// accessibility reports.
func (e *Env) SelectSourceFindings(report *jsv.Object, skipped SkippedRules, options SelectOptions) []*jsv.Object {
	if options.Pillar == "" {
		options.Pillar = "performance"
	}
	e.selectCommon(report, skipped, options, false)
	return Findings(report)
}

// SelectSecurityFindings is source-report selectFindings: the common selection, then the security impact levels where
// a finding has none, --min-impact and the impact order.
func (e *Env) SelectSecurityFindings(report *jsv.Object, skipped SkippedRules, options SelectOptions) []*jsv.Object {
	options.Pillar = "security"
	e.selectCommon(report, skipped, options, true)
	impactByRule := rules().Pillars["security"].ImpactByRule
	findings := Findings(report)
	for _, finding := range findings {
		if current := finding.Get("impactLevel"); current == nil || jsv.IsUndefined(current) {
			if level, ok := impactByRule[finding.Str("ruleId")]; ok {
				finding.Set("impactLevel", level)
			} else {
				finding.Set("impactLevel", jsv.Undefined)
			}
		}
	}
	findings = SortByImpactWithinFiles(FilterMinImpact(findings, options.MinImpact))
	SetFindings(report, findings)
	return findings
}
