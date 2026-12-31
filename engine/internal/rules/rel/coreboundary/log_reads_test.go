package coreboundary

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestLoggedWithoutStackSelectsFirstLogAfterCheckingAllReads(t *testing.T) {
	for _, sample := range []struct {
		body string
		line int
	}{
		{"logger.error(error.message)\nlogger.error(error.message)", 2},
		{"if (fatal) { logger.error(error.message); throw error }\nlogger.error(error.message)", 3},
		{"if (fatal) { logger.error(error.message); throw error }", 0},
		{"logger['error'](error.message)", 2},
		{"logger[method](error.message)", 0},
		{"logger['info'](error.message)", 0},
		{"cache['error'](error.message)", 0},
		{"const reason = error.message\nlogger.error(error.message)", 3},
		{"logger.error(error.message)\nlogger.error(error)", 0},
		{"logger.error(error.message)\nthrow error", 0},
	} {
		statement := errorValueStatement("try {} catch (error) {\n" + sample.body + "\n}")
		context := rule.NewContext(nil, nil, ast.GetSourceFileOfNode(statement), "rel")
		var findings []*rule.Finding
		checkLoggedWithoutStack(statement.AsTryStatement().CatchClause, context, "app.ts", &findings)
		if sample.line == 0 && len(findings) == 0 {
			continue
		}
		if len(findings) != 1 || findings[0].Line() != sample.line {
			t.Errorf("for %q expected log on line %d, got %v", sample.body, sample.line, findings)
		}
	}
}

func TestComputedFailureLogWithChecker(t *testing.T) {
	project := testprogram.New(t, map[string]string{"app.ts": "declare const logger: { error(message: string): void }; logger['error']('failed')"})
	call := project.File(t, "app.ts").Statements.Nodes[1].Expression()
	if !isFailureLog(call, project.Checker) {
		t.Fatal("expected the static error method of logger")
	}
}

func TestLoggedWithoutStackRequiresForwardedExitStatus(t *testing.T) {
	for _, sample := range []struct {
		status, forward, extra string
		want                   int
	}{
		{"2", "code => { process.exit(code) }", "", 0},
		{"1", "status => process.exit(status)", "", 0},
		{"0", "code => process.exit(code)", "", 1},
		{"2", "code => process.exit(0)", "", 1},
		{"2", "code => report(code)", "", 1},
		{"2", "code => process.exit(code)", "export {run}", 1},
		{"2", "code => process.exit(code)", "run()", 1},
	} {
		entry := errorValueStatement("async function run() {try {} catch (err) { console.error(err.message); return " +
			sample.status + " }} run().then(" + sample.forward + ").catch(err => process.exit(1)); " + sample.extra)
		context := rule.NewContext(nil, nil, ast.GetSourceFileOfNode(entry), "rel")
		clause := entry.Body().AsBlock().Statements.Nodes[0].AsTryStatement().CatchClause
		var findings []*rule.Finding
		checkLoggedWithoutStack(clause, context, "app.ts", &findings)
		if len(findings) != sample.want {
			t.Errorf("%+v: got %d stack warnings", sample, len(findings))
		}
	}
}

func TestLoggedWithoutStackFinallyOverridesStatus(t *testing.T) {
	for _, sample := range []struct {
		cleanup string
		want    int
	}{
		{"return 0", 1},
		{"if (reset) return 0", 1},
		{"cleanup(() => { return 0 })", 0},
	} {
		entry := errorValueStatement("async function run() {try {} catch (err) { console.error(err.message); return 2 } finally { " +
			sample.cleanup + " }} run().then(code => process.exit(code)).catch(err => process.exit(1));")
		context := rule.NewContext(nil, nil, ast.GetSourceFileOfNode(entry), "rel")
		clause := entry.Body().AsBlock().Statements.Nodes[0].AsTryStatement().CatchClause
		var findings []*rule.Finding
		checkLoggedWithoutStack(clause, context, "app.ts", &findings)
		if len(findings) != sample.want {
			t.Errorf("finally { %s }: got %d stack warnings, want %d", sample.cleanup, len(findings), sample.want)
		}
	}
}
