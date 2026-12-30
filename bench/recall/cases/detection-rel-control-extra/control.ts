declare function loadCount(): number;
declare function closeReport(): void;

export function maskedCount() {
  try {
    return loadCount();
  } finally {
    closeReport();
    return 0; // expect: return-in-finally
  }
}

export function countWithCleanup() {
  try {
    return loadCount();
  } finally {
    closeReport(); // clean: return-in-finally
  }
}

// The physical line break makes JavaScript return undefined.
// prettier-ignore
export function brokenSummary(count: number) {
  // expect-next: return-newline
  return
    ({ count }); // expect: unreachable-code
}

export function summary(count: number) {
  return { count }; // clean: return-newline
}

export function prematureExit(count: number) {
  return count;
  closeReport(); // expect: unreachable-code
}

export function closeBeforeExit(count: number) {
  closeReport(); // clean: unreachable-code
  return count;
}

export function requireCount(count: number) {
  if (count < 0) throw 'Invalid count'; // expect: throw-non-error
  return count;
}

export function requireValidCount(count: number) {
  if (count < 0) throw new Error('Invalid count'); // clean: throw-non-error
  return count;
}
