// Some tests walk the AST themselves and keep only counts, lines, or rule IDs.
// Tap their report callback before that projection and keep one record per walk.
export function tapReports(context, sourceFile, entry, intendedRule, options = {}) {
  const expected = [];
  const { program, strictNullChecks, verbatimModuleSyntax, fireAndForgetNames, report } = context;
  context.report = function (node, ruleId, message, contextualReason, details) {
    const { line, character } = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
    expected.push({
      file: sourceFile.fileName,
      line: line + 1,
      column: character + 1,
      ruleId,
      message,
      contextualReason,
      ...details,
    });
    return report.apply(this, arguments);
  };
  return () => {
    context.report = report;
    if (globalThis.__insideAnalyzer()) return;
    const { checker = 'perf', ...mode } = options;
    const policy = {
      strictNullChecks,
      verbatimModuleSyntax,
      fireAndForgetNames: fireAndForgetNames && [...fireAndForgetNames],
      // createRuleContext supplies inert predicates. The adapters below name any overrides.
      isRepeated: context.isRepeated ? false : undefined,
      isPackageType: context.isPackageType ? false : undefined,
      ...mode,
    };
    globalThis.__fixture({
      checker,
      entry,
      sourceFile,
      program,
      target: sourceFile.fileName,
      policy,
      expected,
      ruleIds: intendedRule ? [intendedRule] : [...new Set(expected.map((finding) => finding.ruleId))],
    });
  };
}

const walkArguments = {
  'request/password-hashing': "sourceFile, 'checkPasswordHashing', 'password-hash-sync-in-async'",
  'request/password-hashing-watch': "helper, 'checkPasswordHashing', 'password-hash-sync-in-async', {watch: true}",
  'request/read-modify-write-libraries':
    "sourceFile, 'backend-mastery.check', raceRule, {isPackageType: 'typeFromPackage'}",
  'request/backend-mastery': "sourceFile, 'backend-mastery.check', intendedRule, {isPackageType: 'typeFromPackage'}",
  'request/http-timeouts-semantics': "sourceFile, 'http-timeouts.check', rule",
  'orm/prisma': "sourceFile, 'checkPrismaRawTemplate', 'prisma-query-in-loop'",
  'datastores/redis': "sourceFile, 'checkRedisCall', undefined, {portableTypes, isRepeated: 'isRepeated'}",
  'improve-loops':
    "sourceFile, ...(check === checkPureJsHashing ? ['pure-js-hashing.check', 'password-hash-pure-js'] : ['service-loops.check', 'service-query-in-loop'])",
};

function instrumentWalk(name, source) {
  if (name === 'request/backend-mastery') {
    source = source
      .replace('function scan(sourceFile, program)', 'function scan(sourceFile, program, intendedRule)')
      .replace('scan(sourceFile, program).filter((finding)', 'scan(sourceFile, program, ruleId).filter((finding)')
      .replace(
        'scan(sourceFile, program).filter((candidate)',
        'scan(sourceFile, program, httpRule).filter((candidate)',
      );
  }
  if (Object.hasOwn(walkArguments, name)) {
    return source
      .replace('(function visit(node) {', `const finishWalk = __tapReports(context, ${walkArguments[name]});$&`)
      .replace(/}\)\((?:sourceFile|helper)\);/, '$&finishWalk();');
  }
  switch (name) {
    case 'request/phase5-rules':
      return source
        .replace('function runPhase5(sourceFile, program)', 'function runPhase5(sourceFile, program, intendedRule)')
        .replace('runPhase5(target, program)', 'runPhase5(target, program, ruleId)')
        .replace(
          'collectPhase5PerfFindings(sourceFile, context);',
          "const finishWalk = __tapReports(context, sourceFile, 'collectPhase5PerfFindings', intendedRule, {isPackageType: 'typeFromPackage'});$&finishWalk();",
        );
    case 'collections/array-drains':
      return source
        .replaceAll(
          /const context = createRuleContext\(program, .*?\);/g,
          "$&const finishWalk = __tapReports(context, sourceFile, 'checkArrayDrain', 'array-shift-in-fifo-drain');",
        )
        .replaceAll('assert.equal(reports, loopCount / 2);', 'finishWalk();$&');
    case 'datastores/postgres':
      return source
        .replace(
          'checkPostgresCall(calls[1], helpers.createRuleContext(program, {',
          'const context = helpers.createRuleContext(program, {',
        )
        .replace(
          /}\)\);(\s+return reported;)/,
          "});const finishWalk = __tapReports(context, sourceFile, 'checkPostgresCall', 'pg-query-in-loop', {callIndex: 1, lookupIsPg, isRepeated: true, isPackageType: 'clientOrLookupIsPg'});checkPostgresCall(calls[1], context);finishWalk();$1",
        );
    case 'review-orm':
      return source
        .replaceAll(
          /const \{ checkedCalls, bodyWalks } = checkLoopCalls\(sourceFile, \(call\) => (checkRedisCall|checkPostgresCall)\(call, context\)\);/g,
          (statement, entry) => {
            const isPg = entry === 'checkPostgresCall';
            const rule = isPg ? 'pg-query-in-loop' : 'redis-command-in-loop';
            return `const finishWalk = __tapReports(context, sourceFile, '${entry}', '${rule}', {isRepeated: 'isRepeated', isPackageType: ${isPg}});${statement}finishWalk();`;
          },
        )
        .replace('})(owner);', '$&finishWalk();')
        .replace(
          'const readFunctionText =',
          "const finishWalk = __tapReports(context, sourceFile, 'find-then-create.check', 'find-then-create-race');$&",
        );
    case 'query-loops/guard-queries-scan-order':
      return source.replace(
        'check(guardCall(sourceFile), queryContext);',
        "const finishWalk = __tapReports(queryContext, sourceFile, 'guard-queries.check', 'guard-query-per-request', {emptyDirectoryListing: true});$&finishWalk();",
      );
    case 'orm/mongoose-patterns':
      return source.replace(
        'visit(file);',
        "const finishWalk = __tapReports(rule, file, 'mongoose-patterns.check', 'mongoose-hydrate-for-to-object', {unresolvedIdentifier: 'user'});$&finishWalk();",
      );
    case 'security/exposure-fast-paths':
      return source
        .replace(
          'for (const statement of body.statements) {',
          "const finishWalk = __tapReports(context, sourceFile, 'prototype-pollution.checkAssignment', 'prototype-pollution', {checker: 'sec', stubTaint: true});$&",
        )
        .replace('assert.deepEqual(traceInputs,', 'finishWalk();$&')
        .replace(
          'checkCall(statement.expression, context);',
          "const finishWalk = __tapReports(context, sourceFile, 'url-secrets.checkCall', 'secret-in-url-query', {checker: 'sec', stubTaint: true});$&finishWalk();",
        );
    default:
      return source;
  }
}

export function transformPerfDirect(relativePath, source) {
  if (!relativePath.startsWith('test/') || !relativePath.endsWith('.test.js')) return source;
  const name = relativePath.replace(/^test\/(performance\/)?/, '').replace(/\.test\.js$/, '');
  const transformed = instrumentWalk(name, source);
  if (transformed === source) return source;
  return `import { tapReports as __tapReports } from '${import.meta.url}';` + transformed;
}
