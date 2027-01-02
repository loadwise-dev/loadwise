package asyncasync

import "testing"

func TestRetryDelayDuringRequestEvaluation(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare function sleep(ms: number): Promise<void>;
const pacedUrl = {
  then(resolve: (url: string) => void) { setTimeout(() => resolve("/status"), 500) }
};
function fixedUrl(_unused: () => Promise<string>) { return "/status" }
async function pacedRequest() {
  while (true) {
    try { return await fetch(await pacedUrl) }
    catch (failure) {
      if (failure instanceof TypeError) continue;
      await sleep(500);
    }
  }
}
async function immediateRequest() {
  while (true) {
    try { return await fetch(fixedUrl(async () => await pacedUrl)) }
    catch (failure) {
      if (failure instanceof TypeError) continue;
      await sleep(500);
    }
  }
}
`, []string{"immediateRequest"})
}

func TestRetryDelayTargetsAndCleanup(t *testing.T) {
	checkAsyncReports(t, RetryBackoffCheck, `
declare function sleep(ms: number): Promise<void>;
async function retryConnectionFailure() {
  poll: while (true) {
    try { return await fetch("/status") }
    catch (failure) {
      if (failure instanceof TypeError) { continue poll }
      await sleep(500);
    }
  }
}
async function retryAnyError() {
  while (true) {
    try { return await fetch("/status") }
    catch (failure) {
      if (failure instanceof Error) continue;
      await sleep(500);
    }
  }
}
async function nextReplica(replicas: string[]) {
  while (true) {
    try { return await fetch("/status") }
    catch (failure) {
      for (const replica of replicas) {
        if (failure instanceof TypeError) continue;
        return await fetch(replica);
      }
      await sleep(500);
    }
  }
}
async function retryOuterBatch() {
  batch: while (true) {
    await sleep(500);
    while (true) {
      try { return await fetch("/status") }
      catch (failure) {
        if (failure instanceof TypeError) continue batch;
        await sleep(500);
      }
    }
  }
}
async function waitBeforeRequest() {
  while (true) {
    try { await sleep(200); return await fetch("/status") }
    catch (failure) {
      if (failure instanceof TypeError) continue;
      await sleep(500);
    }
  }
}
async function waitDuringCleanup() {
  while (true) {
    try { return await fetch("/status") }
    catch (failure) {
      if (failure instanceof TypeError) continue;
      await sleep(500);
    } finally { await sleep(200) }
  }
}
async function waitOnIncrement() {
  for (;; await sleep(200)) {
    try { return await fetch("/status") }
    catch (failure) {
      if (failure instanceof TypeError) continue;
      await sleep(500);
    }
  }
}
async function waitInsideGuard() {
  while (true) {
    try { return await fetch("/status") }
    catch (failure) {
      if (failure instanceof TypeError) { await sleep(200); continue }
      await sleep(500);
    }
  }
}
async function recoveredRequest() {
  while (true) {
    try { return await fetch("/status").catch(() => null) }
    catch (failure) {
      if (failure instanceof TypeError) continue;
      await sleep(500);
    }
  }
}
async function shadowedFailureType() {
  class TypeError extends Error {}
  while (true) {
    try { return await fetch("/status") }
    catch (failure) {
      if (failure instanceof TypeError) continue;
      await sleep(500);
    }
  }
}
async function unrelatedError() {
  const previous = new RangeError("invalid cursor");
  while (true) {
    try { return await fetch("/status") }
    catch (failure) {
      if (previous instanceof TypeError) continue;
      await sleep(500);
    }
  }
}
`, []string{"retryConnectionFailure", "retryAnyError"})
}
