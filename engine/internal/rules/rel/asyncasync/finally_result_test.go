package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestDiscardedRejectionAfterCleanup(t *testing.T) {
	const source = `
declare function logDone(): void
declare const skip: boolean
async function returnStatus() {
  try { await fetch("/jobs") } finally { const done = true; return done }
}
async function logThenReturn() {
  try { await fetch("/jobs") } finally { logDone(); return }
}
async function overrideRecovery() {
  try { await fetch("/jobs") } catch { await fetch("/fallback") }
  finally { const done = true; return done }
}
async function cleanupOnly() {
  try { await fetch("/jobs") } finally { const done = true }
}
async function conditional() {
  try { await fetch("/jobs") } finally { if (skip) return }
}
async function nested() {
  try { await fetch("/jobs") } finally { const later = () => { return true } }
}
async function failedCleanup() {
  try { await fetch("/jobs") } finally { await fetch("/cleanup"); return }
}
async function forwardCleanup() {
  try { await fetch("/jobs") } finally { logDone(); return fetch("/cleanup") }
}
async function start() {
  returnStatus()
  logThenReturn()
  overrideRecovery()
  cleanupOnly()
  conditional()
  nested()
  failedCleanup()
  forwardCleanup()
}`
	want := []string{"cleanupOnly()", "conditional()", "nested()", "failedCleanup()", "forwardCleanup()"}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}
