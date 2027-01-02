package filesinjection

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// sourcedTaint is fakeTaint with the source kind the taint engine records.
type sourcedTaint struct {
	fakeTaint
	kind string
}

func (taint sourcedTaint) Trace(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace {
	trace := taint.fakeTaint.Trace(expression, sinkKind, parameterModel)
	if trace != nil {
		trace.SourceKind = taint.kind
	}
	return trace
}

func TestCodeInjectionProofNeedsRequestData(t *testing.T) {
	for _, test := range []struct{ source, kind, want string }{
		{`declare const req: any; eval(req.body.total);`, "request", evidence.RequestRunAsCode},
		{`declare const req: any; eval(req.body.total);`, "archive-entry", ""},
		{`declare const req: any; import(req.body.total);`, "request", ""},
		{`declare const req: any; setTimeout(req.body.total);`, "request", ""},
	} {
		var reports []reportedFinding
		context := securityContext(t, test.source, &reports)
		context.Taint = sourcedTaint{fakeTaint{context: context}, test.kind}
		proofs := []string{}
		context.Context.Reporter = func(_ *rule.Context, reported rule.Report) {
			proof := ""
			if reported.Details != nil {
				proof = reported.Details.String("confidenceReason")
			}
			proofs = append(proofs, proof)
		}
		runChecks(context)
		if len(proofs) != 1 || proofs[0] != test.want {
			t.Errorf("%s from %s: got proofs %q, want %q", test.source, test.kind, proofs, test.want)
		}
	}
}

func TestOpenAdminPortIsProven(t *testing.T) {
	const source = `resource "aws_security_group" "ssh" {
  ingress {
    from_port   = 22
    to_port     = 22
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }
}`
	findings := CheckTerraform(source)
	if len(findings) != 1 || findings[0].String("confidenceReason") != evidence.AdminPortOpenToAll {
		t.Fatalf("want one proven open port, got %d findings", len(findings))
	}
}

func TestDisabledFirewallRuleIsNotReported(t *testing.T) {
	for disabled, want := range map[string]int{"true": 0, "false": 1} {
		source := "resource \"google_compute_firewall\" \"ssh\" {\n  disabled = " + disabled + "\n  source_ranges = [\"0.0.0.0/0\"]\n  allow {\n    protocol = \"tcp\"\n    ports = [\"22\"]\n  }\n}"
		if findings := CheckTerraform(source); len(findings) != want {
			t.Errorf("disabled = %s: got %d findings, want %d", disabled, len(findings), want)
		}
	}
}
