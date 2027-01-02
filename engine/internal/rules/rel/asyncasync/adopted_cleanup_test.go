package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestDiscardedCleanupAlias(t *testing.T) {
	const source = `
async function adopted() {
  try { await fetch("/jobs") } finally { const cleanup = Promise.reject(new Error()); return cleanup }
}
async function ignored() {
  try { await fetch("/jobs") } finally { const cleanup = Promise.reject(new Error()); return void cleanup }
}
async function assigned() {
  try { await fetch("/jobs") } finally {
    let cleanup = Promise.reject<number>()
    cleanup = Promise.resolve(1)
    return cleanup
  }
}
async function recovered() {
  try { await fetch("/jobs") } finally { const cleanup = Promise.reject().catch(() => 1); return cleanup }
}
async function delayed() {
  try { await fetch("/jobs") } finally { const cleanup = () => Promise.reject(); return cleanup }
}
async function start() {
  adopted()
  ignored()
  assigned()
  recovered()
  delayed()
  await adopted().catch(() => 0)
}`
	const replaced = `
async function direct() {
  try { await fetch("/jobs") } finally { return Promise.reject() }
}
async function alias() {
  try { await fetch("/jobs") } finally { const cleanup = Promise.reject(); return cleanup }
}
Object.assign(Promise, { reject: () => Promise.resolve(1) })
async function start() { direct(); alias() }
`
	for _, proofOnly := range []bool{false, true} {
		check := func(name, input string, want []string) {
			t.Helper()
			got := confirmedCalls(t, input, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
			if !slices.Equal(got, want) {
				t.Errorf("%s proofOnly=%t confirmed %q, want %q", name, proofOnly, got, want)
			}
		}
		check("adopted result", source, []string{"adopted()"})
		check("replaced native method", replaced, nil)
	}
}
