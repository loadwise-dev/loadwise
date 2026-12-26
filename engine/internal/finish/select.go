package finish

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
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

// SelectOptions are the PrintValues selectFindings reads.
type SelectOptions struct {
	// Changed-line filters and baselines run after selection and may remove the source declaration.
	Filtered bool
	// Pillar is values.sourcePillar ?? 'performance' (always "security" for the security report).
	Pillar   string
	Settings *Settings
	// Ignore is values.ignore: the --ignore rule ids.
	Ignore []string
	// IncludeContextual is values['include-contextual']; nil for undefined, which skips the contextual selection.
	IncludeContextual *bool
	// MinImpact is values['min-impact'], "" for undefined. Only the security selection applies it.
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
			contextualCount++
			return !*options.IncludeContextual
		})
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
