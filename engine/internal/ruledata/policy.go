package ruledata

// PolicyData is policy.json: what shows by default, what a review comment may dismiss and where the rule pages are.
type PolicyData struct {
	StrictPillars              []string          `json:"strictPillars"`
	DefaultAdmittedRules       []string          `json:"defaultAdmittedRules"`
	ReviewFirstRules           []string          `json:"reviewFirstRules"`
	ReviewFirstReason          string            `json:"reviewFirstReason"`
	UnprovenRuleReason         string            `json:"unprovenRuleReason"`
	ProviderTokenEvidence      string            `json:"providerTokenEvidence"`
	CompletePrivateKeyEvidence string            `json:"completePrivateKeyEvidence"`
	SecretRules                []string          `json:"secretRules"`
	DependencyRule             string            `json:"dependencyRule"`
	ShownWhenConfirmed         map[string]string `json:"shownWhenConfirmed"`
	AdditionalConfirmation     map[string]string `json:"additionalConfirmation"`
	UndismissableRules         []string          `json:"undismissableRules"`
	RulePagesURL               string            `json:"rulePagesUrl"`
	UndocumentedRules          []string          `json:"undocumentedRules"`
}

// Policy is the decoded policy.json.
var Policy = lazy[PolicyData]("policy.json")
