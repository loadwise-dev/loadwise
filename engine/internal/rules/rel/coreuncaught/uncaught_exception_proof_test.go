package coreuncaught

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestUncaughtExceptionProof(t *testing.T) {
	for _, test := range []struct {
		handler string
		proven  bool
	}{
		{"(error) => { logger.error(error) }", true},
		{"(error) => { if (error.code === 'EPIPE') return; console.error(error) }", true},
		{"(error) => { process.send({ error }) }", false},
		{"(error) => { report(error) }", false},
	} {
		source := uncaughtSource("process.on('uncaughtException', " + test.handler + ")")
		handler := source.Statements.Nodes[0].Expression().Arguments()[1]
		if got := onlyLogs(handler); got != test.proven {
			t.Errorf("onlyLogs(%s) = %v, want %v", test.handler, got, test.proven)
		}
	}
	for _, proofOnly := range []bool{false, true} {
		for handler, proven := range map[string]bool{"(error) => { console.error(error) }": true, "(error) => { this.report(error) }": false} {
			project := testprogram.New(t, map[string]string{"server.ts": "process.on('uncaughtException', " + handler + ")\nexport {}"})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "server.ts"), "rel")
			context.Scan.ProofOnlyRules = map[string]bool{uncaughtExceptionRule: proofOnly}
			CheckUncaughtException(context)
			findings := context.Findings()
			if wantReported := proven || !proofOnly; (len(findings) == 1) != wantReported {
				t.Errorf("proofOnly=%t %s reported %d findings", proofOnly, handler, len(findings))
				continue
			}
			if len(findings) == 1 && (findings[0].String("confidenceReason") == evidence.LoggedCrash) != proven {
				t.Errorf("%s proof = %v, want %v", handler, !proven, proven)
			}
		}
	}
}
