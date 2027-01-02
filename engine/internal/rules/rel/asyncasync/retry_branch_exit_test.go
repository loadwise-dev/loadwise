package asyncasync

import "testing"

func TestTerminalRetryBranches(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare const stop: boolean, again: boolean;
async function bothExit() {
  while (true) { try { return await fetch("/jobs") } catch { if (stop) return; else break } }
}
async function labeled() {
  retry: while (true) { try { return await fetch("/jobs") } catch (error) { if (stop) { throw error } else { break retry } } }
}
async function cleanupExits() {
  while (true) { try { return await fetch("/jobs") } catch { continue } finally { if (stop) return; else break } }
}
async function unknownPath() {
  while (true) { try { return await fetch("/jobs") } catch { if (stop) return } }
}
async function continueArm() {
  while (true) { try { return await fetch("/jobs") } catch { if (stop) return; else continue } }
}
async function bypass() {
  while (true) { try { return await fetch("/jobs") } catch { if (again) continue; if (stop) return; else break } }
}
async function override() {
  while (true) { try { return await fetch("/jobs") } catch { if (stop) return; else break } finally { continue } }
}
async function intercepted() {
  while (true) { try { try { return await fetch("/jobs") } catch (error) { if (stop) return; else throw error } } catch { continue } }
}
async function switchBreak() {
  while (true) { switch (stop) { default: try { return await fetch("/jobs") } catch { if (stop) return; else break } } }
}
`, []string{"unknownPath", "continueArm", "bypass", "override", "intercepted", "switchBreak"})
}

func TestRetryBranchesWithStackedLabels(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare const stop: boolean, again: boolean;
async function firstLabel() {
  outer: inner: while (true) {
    try { return await fetch("/jobs") }
    catch { if (again) continue outer; if (stop) return; else break }
  }
}
async function lastLabel() {
  outer: inner: while (true) {
    try { return await fetch("/jobs") }
    catch { if (again) continue inner; if (stop) return; else break }
  }
}
async function nestedJump() {
  outer: middle: inner: while (true) {
    try { return await fetch("/jobs") }
    catch { for (const item of [1]) { if (again) continue middle } if (stop) return; else break }
  }
}
async function switchJump() {
  outer: inner: while (true) {
    try { return await fetch("/jobs") }
    catch { switch (again) { case true: continue outer } if (stop) return; else break }
  }
}
async function cleanupJump() {
  outer: inner: while (true) {
    try { return await fetch("/jobs") } catch { continue }
    finally { if (again) continue outer; if (stop) return; else break }
  }
}
async function nestedOnly() {
  outer: inner: while (true) {
    try { return await fetch("/jobs") }
    catch { nested: for (const item of [1]) { if (again) continue nested; continue } if (stop) return; else break }
  }
}
async function switchOnly() {
  outer: inner: while (true) {
    try { return await fetch("/jobs") }
    catch { switch (again) { case true: break } if (stop) return; else break outer }
  }
}
`, []string{"firstLabel", "lastLabel", "nestedJump", "switchJump", "cleanupJump"})
}

func TestRetryBranchesInsideRepeatedWork(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare const retry: boolean;
async function outerRetry() {
  while (true) {
    while (true) { try { return await fetch("/jobs") } catch { if (retry) break; else return } }
  }
}
async function callbackBreak() {
  [1, 2].forEach(async () => {
    while (true) { try { return await fetch("/jobs") } catch { if (retry) break; else return } }
  });
}
async function callbackReturns() {
  [1, 2].map(async function () {
    while (true) { try { return await fetch("/jobs") } catch { if (retry) return; else return false } }
  });
}
async function assignedArrow() {
  const load = async () => {
    while (true) { try { return await fetch("/jobs") } catch { if (retry) return; else break } }
  };
  return load();
}
async function arrowContinues() {
  const load = async () => {
    while (true) { try { return await fetch("/jobs") } catch { if (retry) continue; else break } }
  };
  return load();
}
async function loopOutsideCallback() {
  for (const item of [1, 2]) {
    [item].forEach(async () => {
      while (true) { try { return await fetch("/jobs") } catch { if (retry) return; else break } }
    });
  }
}
async function loopInsideCallback() {
  [1, 2].forEach(async () => {
    while (true) {
      while (true) { try { return await fetch("/jobs") } catch { if (retry) break; else return } }
    }
  });
}
async function cleanupRetry() {
  while (true) {
    try {
      while (true) { try { return await fetch("/jobs") } catch { if (retry) return; else return false } }
    } finally { continue }
  }
}
async function outerCatch() {
  while (true) {
    try {
      while (true) { try { return await fetch("/jobs") } catch (error) { if (retry) throw error; else return } }
    } catch { continue }
  }
}
async function nestedTerminal() {
  while (true) {
    while (true) { try { return await fetch("/jobs") } catch { if (retry) return; else { return false } } }
  }
}
`, []string{"outerRetry", "arrowContinues", "loopInsideCallback", "cleanupRetry", "outerCatch"})
}
