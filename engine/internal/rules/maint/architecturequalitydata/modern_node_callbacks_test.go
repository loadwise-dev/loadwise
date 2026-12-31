package architecturequalitydata

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestNodeCallbackPromiseAdapters(t *testing.T) {
	const file = "/p/src/adapters.ts"
	const source = `import { gzip } from 'node:zlib'
import { randomBytes } from 'node:crypto'
import { readFile } from 'node:fs'
function compress(input) {
  return new Promise((res, rej) => {
    gzip(input, (error, data) => { if (error) return rej(error); return res(data) })
  })
}
const bytes = () => new Promise((resolve, reject) => {
  randomBytes(8, (err, value) => { if (err) reject(err); else resolve(value) })
})

new Promise((resolve, reject) => { readFile(path, (err, data) => { if (err) return reject(err); resolve(data) }) })
new Promise((resolve, reject) => { gzip(input, (err, data) => { if (err) return reject(err); consume(data) }) })
new Promise((resolve, reject) => { gzip(input, (err, data) => { if (err) return report(err); resolve(data) }) })
new Promise((resolve, reject) => { gzip(input, (err, data) => { if (err) return reject(data); resolve(data) }) })

function shadow(Promise) {
  return new Promise((res, rej) => {
    gzip(input, (err, data) => { if (err) return rej(err); res(data) })
  })
}
new Promise((resolve, reject) => {
  for (const file of files) gzip(file, (err, data) => { if (err) return reject(err); resolve(data) })
})
new Promise((resolve, reject) => {
  gzip(input, (err, resolve) => { if (err) return reject(err); resolve(data) })
})
new Promise((resolve, reject) => {
  const options = {}
  gzip(input, options, (err, data) => { if (err) { return reject(err) } resolve(data) })
})`
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, source, core.ScriptKindTS)
	var lines []int
	for _, finding := range checkNodeCallbackApis(IsolatedChecker(nil, parsed), maintanalysis.ReadSource(parsed), file) {
		lines = append(lines, finding.Line())
	}
	if want := []int{13, 14, 15, 16, 20, 24, 27}; !slices.Equal(lines, want) {
		t.Fatalf("node callbacks on lines %v, want %v", lines, want)
	}
}
