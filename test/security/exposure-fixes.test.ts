import { test } from 'node:test';
import assert from 'node:assert/strict';
import { scanWithFixes, onlyChange, withSecurity } from '../performance/site-fix-helpers.js';
import type { TestContext } from 'node:test';
import { ts } from '../../lib/shared/analysis/compiler.js';
import exposureFixes from '../../lib/security/site-fixes/exposure.js';

test('CORS edits verify the property at the reported position before replacing a literal', () => {
  const ruleId = 'cors-credentials-any-origin';
  for (const key of ['credentials', 'origin', '"origin"']) {
    const text = `const options = { ${key}: true };`;
    const sourceFile = ts.createSourceFile('cors.ts', text, ts.ScriptTarget.Latest, true);
    const node = ts.getTokenAtPosition(sourceFile, text.indexOf(key));
    const result = exposureFixes[ruleId]({
      node,
      sourceFile,
      text,
      finding: { ruleId, message: '' },
      load: () => null,
    });
    assert.equal(Boolean(result), key !== 'credentials');
  }
});

function fixedFinding(context: TestContext, ruleId: string, source: string) {
  const { findings } = scanWithFixes(context, { 'main.ts': source }, { analyzers: withSecurity });
  return findings.find((finding) => finding.ruleId === ruleId);
}

// Applies the single change of the fix to the source, then scans the result again.
function afterFix(context: TestContext, ruleId: string, source: string) {
  const finding = fixedFinding(context, ruleId, source);
  assert.ok(finding, `${ruleId} reported nothing`);
  const change = onlyChange(finding);
  assert.ok(change, `${ruleId} offered no fix`);
  const lines = source.split('\n');
  assert.ok(finding.fix, `${ruleId} offered no fix`);
  const fixed = finding.fix.changes[0];
  assert.ok(fixed);
  const start = fixed.line - 1;
  const replaced = [...lines.slice(0, start), fixed.after, ...lines.slice(start + fixed.before.split('\n').length)];
  return { finding, fixedSource: replaced.join('\n'), change };
}

test('a missing httpOnly is added to the options literal or as a new argument', (context) => {
  const withOptions = "declare const res: any;\nres.cookie('session', 'x', { secure: true, sameSite: 'lax' });";
  const first = afterFix(context, 'cookie-missing-security-flags', withOptions);
  assert.match(first.fixedSource, /\{ secure: true, sameSite: 'lax', httpOnly: true \}/);
  assert.equal(fixedFinding(context, 'cookie-missing-security-flags', first.fixedSource), undefined);

  const withoutOptions = "declare const res: any;\nres.cookie('session', 'x');";
  const second = afterFix(context, 'cookie-missing-security-flags', withoutOptions);
  assert.match(second.fixedSource, /res\.cookie\('session', 'x', \{ httpOnly: true \}\);/);
  const remaining = fixedFinding(context, 'cookie-missing-security-flags', second.fixedSource);
  assert.ok(remaining);
  assert.ok(remaining.contextualReason, 'secure and sameSite stay for review');
});

test('httpOnly: false and secure: false are not rewritten', (context) => {
  const source = "declare const res: any;\nres.cookie('session', 'x', { httpOnly: false });";
  const finding = fixedFinding(context, 'cookie-missing-security-flags', source);
  assert.ok(finding);
  assert.equal(finding.fix, undefined);
});

test('ValidationPipe gains whitelist: true and the note warns about stripped properties', (context) => {
  const header = "import { ValidationPipe } from '@nestjs/common';\n";
  const cases = [
    ['new ValidationPipe()', 'new ValidationPipe({ whitelist: true })'],
    ['new ValidationPipe({ transform: true })', 'new ValidationPipe({ transform: true, whitelist: true })'],
    ['new ValidationPipe({ whitelist: false })', 'new ValidationPipe({ whitelist: true })'],
  ];
  for (const [before, after] of cases) {
    const result = afterFix(context, 'nest-validation-without-whitelist', `${header}export const pipe = ${before};`);
    assert.ok(result.fixedSource.includes(after), result.fixedSource);
    assert.ok(result.finding.fix);
    assert.match(result.finding.fix.note ?? '', /stripped/);
    assert.equal(result.finding.fix.requiresReview, true);
    const remaining = fixedFinding(context, 'nest-validation-without-whitelist', result.fixedSource);
    assert.ok(!remaining || remaining.contextualReason, before);
  }
});

test('a namespace-imported ValidationPipe offers the same reviewable whitelist fix', (context) => {
  const source = "import * as nest from '@nestjs/common';\nexport const pipe = new nest.ValidationPipe();";
  const ruleId = 'nest-validation-without-whitelist';
  const result = afterFix(context, ruleId, source);
  assert.match(result.fixedSource, /new nest\.ValidationPipe\(\{ whitelist: true \}\)/);
  assert.equal(result.finding.fix?.requiresReview, true);
  const remaining = fixedFinding(context, ruleId, result.fixedSource);
  assert.ok(remaining?.contextualReason);
  assert.equal(remaining.fix, undefined);
});

test('a ValidationPipe fix updates the last JavaScript whitelist property', (context) => {
  const source =
    "import * as nest from '@nestjs/common';\nnew nest.ValidationPipe({ whitelist: false, whitelist: false });";
  const { findings } = scanWithFixes(context, { 'main.js': source }, { analyzers: withSecurity });
  const change = onlyChange(findings.find(({ ruleId }) => ruleId === 'nest-validation-without-whitelist'));
  assert.match(change?.after ?? '', /whitelist: false, whitelist: true/);
  const effectiveTrue = source.replace(
    'whitelist: false, whitelist: false',
    'whitelist: false, whitelist: true, forbidNonWhitelisted: true',
  );
  const fixed = scanWithFixes(context, { 'main.js': effectiveTrue }, { analyzers: withSecurity });
  assert.ok(!fixed.findings.some(({ ruleId }) => ruleId === 'nest-validation-without-whitelist'));
});

test('GraphQL introspection follows the environment after the fix', (context) => {
  const source =
    'declare class ApolloServer { constructor(options: object); }\nnew ApolloServer({ introspection: true });';
  const result = afterFix(context, 'graphql-introspection-enabled', source);
  assert.match(result.fixedSource, /introspection: process\.env\.NODE_ENV !== 'production' \}/);
  assert.equal(fixedFinding(context, 'graphql-introspection-enabled', result.fixedSource), undefined);
});

test('a cookie that is not a session or token cookie has no finding to fix', (context) => {
  const source = "declare const res: any;\nres.cookie('theme', 'x');";
  const { findings } = scanWithFixes(context, { 'main.ts': source }, { analyzers: withSecurity });
  assert.equal(findings.filter((finding) => finding.ruleId === 'cookie-missing-security-flags').length, 0);
});

test('a script-readable XSRF token cookie without secure keeps its finding and omits httpOnly auto-fix', (context) => {
  const source = [
    'declare const res: any;',
    "res.cookie('XSRF-TOKEN', 't', { secure: false, sameSite: 'strict' });",
    "res.cookie('session', 's', { secure: true, sameSite: 'lax' });",
  ].join('\n');
  const { findings } = scanWithFixes(context, { 'main.ts': source }, { analyzers: withSecurity });
  const cookieFindings = findings.filter((finding) => finding.ruleId === 'cookie-missing-security-flags');
  assert.equal(cookieFindings.length, 2);
  const [xsrf, session] = cookieFindings;
  assert.ok(xsrf && session);
  assert.equal(xsrf.fix, undefined);
  assert.doesNotMatch(xsrf.message, /`httpOnly: true`/);
  assert.ok(session.fix);
  assert.match(session.fix.changes[0]?.after ?? '', /httpOnly: true/);
});
