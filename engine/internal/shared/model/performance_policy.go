// Port of lib/performance/types/performance-policy.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/rule"

// PerformancePolicy is the project policy once validated: `parallelReads` is already indexed by module and export.
// rule.Policy carries it (Data, plus the ruleOptions, isRuleEnabled and performanceRuleEnabled functions answered by
// its Settings).
type PerformancePolicy = *rule.Policy
