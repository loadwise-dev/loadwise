package contracts

import (
	"strings"
	"testing"
)

func TestCompareDtoInstanceProperties(t *testing.T) {
	input := map[string]bool{roleInput: true}
	output := map[string]bool{roleOutput: true}
	both := map[string]bool{roleInput: true, roleOutput: true}
	for _, sample := range []struct {
		name, before, after string
		roles               map[string]bool
		rule, message       string
	}{
		{"static addition", "", "static version: string", input, "", ""},
		{"static removal", "static version: number", "", output, "", ""},
		{"instance replaced by static", "version: number", "static version: number", output, "api-removed-field", "Order.version"},
		{"parenthesized union", "state: ('open' | 'closed')", "state: 'open' | 'closed'", both, "", ""},
		{"grouped union", "state: ('open' | 'closed') | ('hold')", "state: 'hold' | 'closed' | 'open'", both, "", ""},
		{"parenthesized value removed", "state: ('open' | 'closed')", "state: ('open')", input, "api-enum-value-removed", "no longer accepts 'closed'."},
		{"array of literals", "state: ('open' | 'closed')[]", "state: 'open' | 'closed'", input, "api-type-changed", "Order.state"},
		{"default removed", "limit: number = 10", "limit: number", input, "api-required-input", "Order.limit"},
		{"optional after default", "limit: number = 10", "limit?: number", input, "", ""},
		{"default changed", "limit: number = 10", "limit: number = 20", both, "", ""},
		{"quote style", "state: 'open' | 'closed'", `state: "closed" | "open"`, both, "", ""},
		{"escaped spelling", "state: 'open'", `state: "op\u0065n"`, both, "", ""},
		{"mixed spelling", "state: 'open' | number", `state: "open" | number`, both, "", ""},
		{"removed value", "state: 'open' | 'closed'", `state: "open"`, both, "api-enum-value-removed", "no longer accepts 'closed'."},
		{"string versus number", "state: '1'", "state: 1", input, "api-enum-value-removed", "no longer accepts '1'."},
		{"numeric spelling", "state: 0x10 | 1_000 | -2.0 | 1e2", "state: 16 | 1000 | -2 | 100", both, "", ""},
		{"signed zero", "state: -0", "state: 0", both, "", ""},
		{"negative hex", "state: -0x10", "state: -16", both, "", ""},
		{"distinct numeric values", "state: 0x10 | 0x20", "state: 16", input, "api-enum-value-removed", "no longer accepts 0x20."},
		{"bigint versus number", "state: 1n", "state: 1", input, "api-enum-value-removed", "no longer accepts 1n."},
		{"significant whitespace", "state: 'two  words'", "state: 'two words'", output, "api-type-changed", "'two  words' to 'two words'"},
		{"mixed whitespace", "state: 'x  y' | number", "state: 'x y' | number", output, "api-type-changed", "'x  y' | number to 'x y' | number"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			dto := func(property string) string { return "export class Order { " + property + " }" }
			findings, err := compareDto(dto(sample.before), dto(sample.after), "Order", sample.roles, dtoOptions{file: "order.ts"})
			if err != nil {
				t.Fatal(err)
			}
			if sample.rule == "" && len(findings) == 0 {
				return
			}
			if len(findings) != 1 || findings[0].RuleID() != sample.rule || !strings.Contains(findings[0].String("message"), sample.message) {
				t.Errorf("want %q mentioning %q, got %s", sample.rule, sample.message, findingsJSON(findings))
			}
		})
	}
}
