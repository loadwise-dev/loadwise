package coresuspicious

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestUnreachableCodeInDisabledMethods(t *testing.T) {
	const unsupported = "throw new Error('Listing: not supported for this driver'); "
	const logResult = "log.info(`result for ${method}`, result); return result;"
	for _, sample := range []struct {
		body string
		stub bool
	}{
		{"Errors.notImplemented(); return; const data = read(); return data;", true},
		{"const result = create(); " + unsupported + logResult, true},
		{"return; write();", false},
		{"Errors.notImplemented(); return fallback; write();", false},
		{"Errors?.notImplemented(); return; write();", false},
		{"notify(); Errors.notImplemented(); return; write();", false},
		{"if (ready) { Errors.notImplemented(); return; write(); }", false},
		{"throw new Error('No project selected'); " + logResult, false},
		{unsupported + "sendEvent(result); return result;", false},
		{unsupported + "log.info(update(), result); return result;", false},
		{unsupported + "log.info(result); return save(result);", false},
		{unsupported + "persist(); " + logResult, false},
	} {
		file := parseSource("class Adapter { list() { " + sample.body + " } }")
		blocks := nodesOfKind(file, ast.KindBlock)
		found := unreachableCode(last(blocks))
		if found == nil || found.ruleID != "unreachable-code" {
			t.Errorf("lost finding for %q", sample.body)
			continue
		}
		if (found.contextualReason != "") != sample.stub {
			t.Errorf("%q: unexpected reason %q", sample.body, found.contextualReason)
		}
	}
}
