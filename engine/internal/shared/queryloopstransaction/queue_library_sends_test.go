package queryloopstransaction

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestKafkaSendUsesFinalMessagesProperty(t *testing.T) {
	cases := []struct {
		properties string
		report     bool
	}{
		{"messages: [{value: 'one'}]", true},
		{"...options, messages: [one]", true},
		{"[field]: batch, ['messages']: [one]", true},
		{"[messagesKey]: [one], ['topic']: 'events'", true},
		{"messages: [one], ...options", false},
		{"messages: [one], [field]: batch", false},
		{"messages: [one], [messagesKey]: batch", false},
		{"messages: [one], get [messagesKey]() {return batch}", false},
		{"messages: [one], [messagesKey]() {return batch}", false},
		{"messages: [one], messages", false},
		{"messages: [one, two]", false},
		{"messages: [...batch]", false},
		{"messages: [,]", false},
	}
	var script strings.Builder
	script.WriteString(`import { producer } from "kafkajs";
const messagesKey = "messages";
declare const field: string, options: object, one: object, two: object, batch: object[], messages: object[];
`)
	for _, test := range cases {
		script.WriteString("producer.send({" + test.properties + "});\n")
	}
	project := testprogram.New(t, map[string]string{
		"node_modules/kafkajs/index.d.ts": "export declare const producer: {send(record: object): void};",
		"events.ts":                       script.String(),
	})
	context := &rule.Context{Checker: project.Checker}
	checked := 0
	for _, statement := range project.File(t, "events.ts").Statements.Nodes {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		call := statement.Expression()
		test := cases[checked]
		if report := kafkaSend(call, call.Expression(), context) != nil; report != test.report {
			t.Errorf("%s: got report=%t, want %t", test.properties, report, test.report)
		}
		checked++
	}
	if checked != len(cases) {
		t.Fatalf("checked %d sends, want %d", checked, len(cases))
	}
}
