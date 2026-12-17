// Plain JavaScript gives no promise type, so an untyped `.then(fn)` / `.finally(fn)` statement counts as a
// floating promise chain; TypeScript keeps deciding by type.
import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { scanWithFixes } from '../site-fix-helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const rule = 'floating-promise';

function javaScriptFindings(context: test.TestContext, source: string): Finding[] {
  return scanWithFixes(context, { 'repository.js': source }).findings.filter((finding) => finding.ruleId === rule);
}

// Ghost's offer repository before the fix: events dispatch after the transaction commits, and a rollback
// rejects the chained promise with nothing handling it.
test('an untyped .then(fn) left as a statement in an async JavaScript method is reported', (context) => {
  const source = `class OfferRepository {
  async save(offer, options) {
    for (const event of offer.events) {
      options.transacting.executionPromise.then(() => {
        dispatch(event);
      });
    }
  }
}
function dispatch(event) { return event; }
module.exports = OfferRepository;
`;
  const findings = javaScriptFindings(context, source);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 4);
});

test('untyped .finally(fn) and .then(fn).then(fn) chains are reported', (context) => {
  const source = `export async function run(job) {
  job.promise.finally(() => job.close());
  job.promise.then(() => 1).then(() => 2);
}
`;
  assert.deepEqual(
    javaScriptFindings(context, source).map((finding) => finding.line),
    [2, 3],
  );
});

test('untyped JavaScript chains with a rejection handler, awaited, returned or outside async code stay quiet', (context) => {
  const source = `export async function handled(job) {
  job.promise.then(() => 1, (error) => error);
  job.promise.then(() => 1).catch(() => 0);
  await job.promise.then(() => 1);
  return job.promise.then(() => 1);
}
export function synchronous(job) {
  job.promise.then(() => 1);
}
export async function namedCallback(job, onDone) {
  job.promise.then(onDone);
  job.then();
}
`;
  assert.deepEqual(javaScriptFindings(context, source), []);
});

test('TypeScript keeps deciding by type: an any receiver with .then(fn) is not reported', () => {
  const findings = lint('export async function run(job: any) {\n  job.promise.then(() => 1);\n}').filter(
    (finding: Finding) => finding.ruleId === rule,
  );
  assert.deepEqual(findings, []);
});
