package sitefix

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
)

// BuilderModule is one JavaScript site-fix builder module and the rule ids its registry holds.
type BuilderModule struct {
	Module string   `json:"module"`
	Rules  []string `json:"rules"`
}

// Tables is the "sitefix" section of the generated finish data.
type Tables struct {
	BuilderModules []BuilderModule `json:"builderModules"`
	// JavaScriptRules is every rule id with a builder in performance/site-fix.ts, in registry order.
	JavaScriptRules []string `json:"javaScriptRules"`
	// WhyComments is fix-presentation whyComment for every rule that has one.
	WhyComments      map[string]string `json:"whyComments"`
	UnsafeFixReasons map[string]string `json:"unsafeFixReasons"`
}

var tables = sync.OnceValue(func() *Tables {
	loaded := &Tables{}
	if !data.Section("sitefix", loaded) {
		panic("finish/sitefix: the finish data has no sitefix section")
	}
	return loaded
})

// Data returns the generated site-fix tables.
func Data() *Tables { return tables() }

// WhyComment is fix-presentation whyComment: the rule's why as `//` comment lines joined by \n, or "" when the rule
// has none.
func WhyComment(ruleID string) string { return tables().WhyComments[ruleID] }
