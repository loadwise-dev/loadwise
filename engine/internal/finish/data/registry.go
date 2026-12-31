package data

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
)

// ImpactOrder is the ids of a pillar's impact table in the order it is written.
func ImpactOrder(pillar string) []string {
	return pillarFile(pillar).Object("impactByRule").Keys()
}

func pillarFile(pillar string) *jsv.Object {
	name := "rules/" + pillar + ".json"
	parsed, err := jsv.Parse(string(ruledata.Raw(name)))
	if err != nil {
		panic("finish/data: " + name + ": " + err.Error())
	}
	return parsed.(*jsv.Object)
}

// ids is the ids of the named lists, each once, in the order first listed.
type ids struct {
	ordered []string
	seen    map[string]bool
}

func (set *ids) add(values ...string) {
	if set.seen == nil {
		set.seen = map[string]bool{}
	}
	for _, value := range values {
		if !set.seen[value] {
			set.seen[value] = true
			set.ordered = append(set.ordered, value)
		}
	}
}

func list(file *jsv.Object, key string) []string {
	items, _ := file.Array(key)
	values := make([]string, len(items))
	for index, item := range items {
		values[index] = item.(string)
	}
	return values
}

func texts(file *jsv.Object, key string) map[string]string {
	table := file.Object(key)
	values := make(map[string]string, table.Len())
	for _, member := range table.Members() {
		values[member.Key] = member.Value.(string)
	}
	return values
}

func lists(file *jsv.Object, key string) map[string][]string {
	table := file.Object(key)
	values := make(map[string][]string, table.Len())
	for _, member := range table.Members() {
		values[member.Key] = list(table, member.Key)
	}
	return values
}

// knownRules is each pillar's configurable ids, as the TypeScript readers in lib/shared/rules build them.
func knownRules(pillar string, file *jsv.Object) []string {
	var known ids
	switch pillar {
	case "performance":
		for _, key := range []string{"sourceRules", "indexRules", "databaseRules"} {
			known.add(list(file, key)...)
		}
	case "reliability":
		for _, key := range []string{"sourceRules", "migrationRules", "contractRules", "polyglotRules"} {
			known.add(list(file, key)...)
		}
	case "security":
		known.add(file.Object("movedRuleInfo").Keys()...)
		for _, group := range file.Object("groups").Members() {
			known.add(group.Value.(*jsv.Object).Keys()...)
		}
		known.add(list(file, "unfixedKnownRules")...)
	default:
		known.add(list(file, "knownRules")...)
	}
	return known.ordered
}

// fillRules derives the rule registry from the rule data, kept in step with what Node's config loading derives
// (lib/shared/rule-registry.ts, review-first-rules.ts).
func fillRules(rules *Rules) {
	policy := ruledata.Policy()
	rules.Pillars = map[string]PillarRules{}
	var configured, polyglot, subcommand, withImpact ids
	requested := map[string]bool{}
	pillarOf := map[string]string{}
	for _, pillar := range rules.PillarOrder {
		file := pillarFile(pillar)
		tables := PillarRules{
			KnownRules:        knownRules(pillar, file),
			ImpactByRule:      texts(file, "impactByRule"),
			DescriptionByRule: texts(file, "descriptionByRule"),
			ContractRules:     list(file, "failOnContractRules"),
		}
		rules.Pillars[pillar] = tables
		configured.add(tables.KnownRules...)
		polyglot.add(list(file, "polyglotRules")...)
		for _, ruleID := range file.Object("impactByRule").Keys() {
			withImpact.add(ruleID)
			if pillarOf[ruleID] == "" {
				pillarOf[ruleID] = pillar
			}
		}
		for _, ruleID := range tables.ContractRules {
			requested[ruleID] = true
		}
		if pillar == "reliability" {
			subcommand.add(list(file, "migrationRules")...)
			subcommand.add(list(file, "contractRules")...)
		}
	}
	configured.add(polyglot.ordered...)
	rules.ConfiguredRuleIDs = configured.ordered
	rules.SubcommandScanRules = subcommand.ordered
	for _, ruleID := range subcommand.ordered {
		requested[ruleID] = true
	}

	var every ids
	every.add(configured.ordered...)
	every.add(withImpact.ordered...)
	rules.ByRule = make(map[string]RuleInfo, len(every.ordered))
	for _, ruleID := range every.ordered {
		pillar, registered := pillarOf[ruleID]
		info := RuleInfo{HiddenByDefault: slices.Contains(policy.ReviewFirstRules, ruleID) ||
			registered && slices.Contains(policy.StrictPillars, pillar) && configured.seen[ruleID] &&
				!slices.Contains(policy.DefaultAdmittedRules, ruleID) && !requested[ruleID]}
		if registered {
			info.Pillar = &pillar
			if !slices.Contains(policy.UndocumentedRules, ruleID) {
				page := policy.RulePagesURL + "/" + pillar + "/" + ruleID
				info.DocURL = &page
			}
		}
		rules.ByRule[ruleID] = info
	}

	rules.SecurityCwe = lists(pillarFile("security"), "cweByRule")
	rules.WcagCriteriaByRule = lists(pillarFile("accessibility"), "wcagCriteriaByRule")
	rules.DefaultAdmittedRules = policy.DefaultAdmittedRules
	rules.ReviewFirstRules = policy.ReviewFirstRules
	rules.StrictPillars = policy.StrictPillars
	rules.SecretRules = policy.SecretRules
	rules.DependencyRule = policy.DependencyRule
	rules.ReviewFirstReason = policy.ReviewFirstReason
	rules.UnprovenRuleReason = policy.UnprovenRuleReason
	rules.ProviderTokenEvidence = policy.ProviderTokenEvidence
	rules.CompletePrivateKeyEvidence = policy.CompletePrivateKeyEvidence
}
