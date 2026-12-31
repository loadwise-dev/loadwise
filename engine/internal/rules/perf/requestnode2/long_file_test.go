package requestnode2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func numbered(count int, line string) string {
	var source strings.Builder
	for index := range count {
		fmt.Fprintf(&source, strings.ReplaceAll(line, "#", "%[1]d")+"\n", index)
	}
	return source.String()
}

// reportsInLongFile counts the findings of a call rule and fails when it does not finish in time.
func reportsInLongFile(t *testing.T, source string, check func(call *ast.Node, file *ast.SourceFile, context *rule.Context)) int {
	t.Helper()
	project := testprogram.New(t, map[string]string{"long.ts": source})
	file := project.File(t, "long.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	reported := 0
	context.Reporter = func(*rule.Context, rule.Report) { reported++ }
	jsretest.FinishesSoon(t, func() {
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				check(node, file, context)
			}
		}
	})
	return reported
}

func checkListener(call *ast.Node, _ *ast.SourceFile, context *rule.Context) {
	checkNodeEventListenerLeak(call, context)
}

func TestManyListenersInOneHook(t *testing.T) {
	const listeners = 10_000
	reported := reportsInLongFile(t, "declare const bus: any, handle: any;\nuseEffect(() => {\n"+
		numbered(listeners, "const held# = bus.on('event#', handle);")+"}, []);\n", checkListener)
	if reported != listeners {
		t.Errorf("%d listeners reported, want %d", reported, listeners)
	}
}

func TestManyListenersInOneComponent(t *testing.T) {
	const listeners = 10_000
	reported := reportsInLongFile(t, "declare const bus: any, handle: any;\nfunction setup() {\n"+
		numbered(listeners, "onMounted(() => { bus.on('event#', handle); });")+"onUnmounted(() => bus.off('event7', handle));\n}\n", checkListener)
	if reported != listeners-1 {
		t.Errorf("%d listeners reported, want %d", reported, listeners-1)
	}
}

func TestManyReadsOfOneModel(t *testing.T) {
	const reads = 15_000
	reported := reportsInLongFile(t, `import { Model, DataTypes } from "sequelize";
class Product extends Model {}
Product.init({name: DataTypes.STRING}, {modelName: "product"});
`+numbered(reads, "export async function read#() { return await Product.findAll({limit: #}); }"), checkSequelizeMissingRaw)
	if reported != reads {
		t.Errorf("%d reads reported, want %d", reported, reads)
	}
}
