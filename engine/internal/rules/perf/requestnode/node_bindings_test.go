package requestnode

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestBlockingCalleeForms(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/multer/index.d.ts": `export function diskStorage(options: unknown): unknown`,
		"server.ts": `import * as fs from 'node:fs'
 import {gzipSync as compress} from 'node:zlib'
 import {diskStorage} from 'multer'
 async function handler(key: string, local: typeof fs) {
   (compress)('record');
   (compress as typeof compress)('body');
   ((fs)['readFileSync'])('query');
   fs[key]('dynamic');
   local['readFileSync']('local');
   fs['gzipSync']('wrong module');
 }
 async function shadow(compress: (s:string)=>void){ (compress)('ignored') }
 diskStorage({destination(local: typeof fs){
   local['readFileSync']('custom');
   fs['gzipSync']('wrong module');
   (fs as typeof fs)['statSync']('path');
   fs['readFileSync']('upload');
 }})
 `,
	})
	file := project.File(t, "server.ts")
	project.Engine.FS = &projectPathFS{FS: project.FS, program: project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	for _, batched := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		var got []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			got = append(got, report.RuleID+":"+tsx.Arguments(report.Node)[0].Text())
		}
		var pending *[]*ast.Node
		if batched {
			pending = &[]*ast.Node{}
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckNodeBlockingCall(context, node, pending)
			}
		})
		if pending != nil {
			FlushBlockingCalls(context, *pending)
		}
		slices.Sort(got)
		want := []string{"node-sync-compression-in-async:body", "node-sync-compression-in-async:record", syncFsRule + ":path", syncFsRule + ":query", syncFsRule + ":upload"}
		if !slices.Equal(got, want) {
			t.Errorf("batched=%t: got %q, want %q", batched, got, want)
		}
	}
}
