// Wrap only imports from tests. The analyzer also calls these functions internally,
// and checkReactBugs itself delegates to other checks (lib/reliability/react-bugs.ts).
const directImport = /^import \{ (check\w+) \} from '(\.\.\/(?:\.\.\/)*lib\/reliability\/[\w-]+\.js)';/gm;

const singleRule = {
  checkBoundaryAccess: 'unguarded-boundary-access',
  checkChildProcesses: 'child-process-without-error-listener',
  checkCrlfLineSplit: 'crlf-unsafe-line-split',
  checkDefaultNumericSorts: 'numeric-array-default-sort',
  checkDiscardedWriteCounts: 'discarded-file-write-count',
  checkInsertTerminators: 'sql-insert-truncated-at-semicolon',
  checkParseFailureReset: 'parse-failure-resets-file',
  checkPoolTimeout: 'pool-without-connection-timeout',
  checkSwallowedErrors: 'swallowed-error',
  checkSwitchExhaustive: 'switch-not-exhaustive',
  checkUncaughtException: 'uncaught-exception-continues',
};

function ruleOptions(entry, [, , third, fourth, program]) {
  const hasChecker = Boolean(third);
  switch (entry) {
    case 'checkSuspiciousLogic':
      return { hasChecker: Boolean(fourth), options: third };
    case 'checkSwallowedErrors':
      return { hasChecker: Boolean(fourth), isGenerated: third };
    case 'checkErrorValues':
      return { hasChecker, supportsErrorOptions: fourth ?? false, hasProgram: Boolean(program) };
    case 'checkPromiseUsage':
    case 'checkDiscardedWriteCounts':
      return { hasChecker, strictNullChecks: fourth };
    case 'checkReactBugs':
      return { hasChecker, projectJsxImportSource: fourth };
    case 'checkPoolTimeout':
      return { hasChecker, configuredTimeout: fourth };
    default:
      return { hasChecker };
  }
}

export function observeDirect(entry, check) {
  return (...args) => {
    const expected = check(...args);
    const [sourceFile, reportedAs] = args;
    if (!globalThis.__insideAnalyzer() && typeof sourceFile.text === 'string') {
      const ruleId = singleRule[entry];
      globalThis.__fixture({
        entry,
        checker: 'rel',
        sourceFile,
        target: sourceFile.fileName,
        reportedAs,
        program: entry === 'checkErrorValues' ? args[4] : undefined,
        policy: ruleOptions(entry, args),
        expected,
        ruleIds: ruleId ? [ruleId] : [...new Set(expected.map((finding) => finding.ruleId))],
      });
    }
    return expected;
  };
}

export function transformDirect(relativePath, source) {
  if (!relativePath.startsWith('test/')) return source;
  let helperImported = false;
  return source.replaceAll(directImport, (statement, entry, specifier) => {
    // Preserve line numbers in the built test's stack traces.
    const helper = helperImported ? '' : `import { observeDirect as __observeDirect } from '${import.meta.url}';`;
    helperImported = true;
    return (
      helper +
      `import { ${entry} as __raw${entry} } from '${specifier}';` +
      `const ${entry} = __observeDirect('${entry}', __raw${entry});`
    );
  });
}
