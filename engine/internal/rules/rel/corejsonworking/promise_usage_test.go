package corejsonworking

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPromiseExecutorSettlesWithFallback(t *testing.T) {
	project := testprogram.New(t, map[string]string{"work.ts": `
declare function load(): Promise<boolean>;
declare function report(error: unknown): void;
declare function stopTimer(): void;
function fallback() { return new Promise<boolean>(async resolve => {
  try { resolve(await load()) } catch { resolve(false) }
}) }
function rejected() { return new Promise<boolean>(async (resolve, reject) => {
  try { resolve(await load()) } catch (error) { reject(error) }
}) }
function mixed() { return new Promise<boolean>(async (resolve, reject) => {
  try { resolve(await load()) } catch (error) { if (error) reject(error); else return resolve(false) }
}) }
function missingBranch() { return new Promise<boolean>(async resolve => {
  try { resolve(await load()) } catch (error) { if (error) resolve(false) }
}) }
function replacement() { return new Promise<boolean>(async resolve => {
  try { resolve(await load()) } catch { resolve(load()) }
}) }
function reassigned() { return new Promise<boolean>(async resolve => {
  resolve = () => {};
  try { resolve(await load()) } catch { resolve(false) }
}) }
function failedCleanup() { return new Promise<boolean>(async resolve => {
  try { resolve(await load()) } catch { resolve(false) } finally { await load() }
}) }
function lateFailure() { return new Promise<boolean>(async resolve => {
  try { resolve(await load()) } catch (error) { resolve(false); throw error }
}) }
function commonSettlement() { return new Promise<boolean>(async resolve => {
  let success = false;
  try { success = await load() } catch (error) { report(error) }
  stopTimer();
  resolve(success);
}) }
function lostFailure() { return new Promise<boolean>(async resolve => {
  try { resolve(await load()) } catch (error) { report(error); return }
  resolve(false);
}) }
function recoveryRejects() { return new Promise<boolean>(async resolve => {
  try { resolve(await load()) } catch { await load() }
  resolve(false);
}) }
function noSettlement() { return new Promise<boolean>(async resolve => {
  try { resolve(await load()) } catch (error) { report(error) }
}) }
`})
	file := project.File(t, "work.ts")
	getWrites := sourceWriteLookup(project.Checker)
	var reported []string
	for _, node := range tsx.Preorder(file) {
		if !ast.IsNewExpression(node) {
			continue
		}
		failure := ignoredAsyncExecutor(node, project.Checker, getWrites)
		if failure == nil {
			continue
		}
		name := tsx.FindAncestor(node, ast.IsFunctionDeclaration).Name().Text()
		if failure.failureInFinally {
			name += " finally"
		}
		if failure.contextualReason != "" {
			name += " contextual"
		}
		reported = append(reported, name)
	}
	want := []string{
		"missingBranch", "replacement", "reassigned", "failedCleanup finally", "lateFailure contextual",
		"commonSettlement contextual", "lostFailure", "recoveryRejects", "noSettlement",
	}
	if !slices.Equal(reported, want) {
		t.Fatalf("reports = %q, want %q", reported, want)
	}
}
