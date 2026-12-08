import assert from 'node:assert/strict';
import test from 'node:test';
import { collectPhase5SecurityFindings } from '../../lib/security/phase5-rules.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import { withProgram } from '../performance/helpers.js';
import { sourceFileEndingWith } from '../types/program-files.js';

const nativeFixture =
  process.env.PERF_CHECK_TEST_NATIVE === '1' ? await import('../performance/native-fixture.js') : undefined;

function findingLines(source: string): number[] {
  const filename = 'server.ts';
  const files = { [filename]: source };
  const lines = (program: ProgramAdapter, file: Parameters<typeof collectPhase5SecurityFindings>[1]) =>
    collectPhase5SecurityFindings(program, file)
      .filter(({ ruleId }) => ruleId === 'graphql-batching-unbounded')
      .map(({ line }) => line ?? 0);
  if (nativeFixture) return nativeFixture.withNativeFixture(filename, files, lines);
  return withProgram('', files, (program) => lines(program, sourceFileEndingWith(program, filename)));
}

test('reads quoted options and treats a nullish depth and undefined validation as unset', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
app.register(mercurius, { 'allowBatchedQueries': true, 'queryDepth': undefined });
app.register(mercurius, { allowBatchedQueries: true, queryDepth: null, validationRules: undefined });
app.register(mercurius, { 'allowBatchedQueries': true, ['queryDepth']: 7 });
app.register(mercurius, { 'allowBatchedQueries': true, 'onlyPersisted': true, persistedQueries });
function configure(undefined: number) {
  app.register(mercurius, { allowBatchedQueries: true, queryDepth: undefined });
}`),
    [2, 3],
  );
});

test('reads constant Mercurius plugin and options aliases when the options cannot escape', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const plugin = mercurius;
const options = { allowBatchedQueries: true };
app.register(plugin, options);
const changed = { allowBatchedQueries: true, queryDepth: 0 };
changed.queryDepth = 7;
app.register(plugin, changed);
const closed = { allowBatchedQueries: true, ...{ allowBatchedQueries: false } };
app.register(plugin, closed);
app.register(plugin, { allowBatchedQueries: true, ...unknownOptions });`),
    [4],
  );
});

test('reads fixed validation arrays and follows imported limit rules stored in local variables', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import rule from 'graphql-depth-limit';
const empty = [];
app.register(mercurius, { allowBatchedQueries: true, validationRules: empty });
const validationRules = [() => ({})];
app.register(mercurius, { allowBatchedQueries: true, validationRules });
const guard = rule(7);
app.register(mercurius, { allowBatchedQueries: true, validationRules: [guard] });
const checks = [guard];
app.register(mercurius, { allowBatchedQueries: true, validationRules: checks });
const configured = [];
configured.push(guard);
app.register(mercurius, { allowBatchedQueries: true, validationRules: configured });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [...externalChecks] });
const externalRules = [getRule()];
app.register(mercurius, { allowBatchedQueries: true, validationRules: externalRules });`),
    [4, 6],
  );
});

test('recognizes statically disabled persisted-only mode and preserves opaque options', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const disabled = !true;
const alias = disabled;
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: alias });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: true && false });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: flag ? false : disabled });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: !disabled });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: getFlag() });`),
    [4, 5, 6],
  );
});

test('ignores unrelated public names while retaining genuinely exported options', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const marker = true;
export { marker as options };
const options = { allowBatchedQueries: true };
app.register(mercurius, options);
const escaped = { allowBatchedQueries: true };
export { escaped as shared };
app.register(mercurius, escaped);
function configure() {
  const escaped = { allowBatchedQueries: true };
  app.register(mercurius, escaped);
}`),
    [5, 11],
  );
});

test('treats const aliases of primitive nullish options as unset', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const noDepth = null;
const aliasedDepth = noDepth;
const noRules = undefined;
app.register(mercurius, { allowBatchedQueries: true, queryDepth: aliasedDepth, validationRules: noRules });
const absent = void unused();
app.register(mercurius, { allowBatchedQueries: true, queryDepth: absent });
let mutableDepth = null;
app.register(mercurius, { allowBatchedQueries: true, queryDepth: mutableDepth });
function configure(undefined: unknown) {
  const alias = undefined;
  app.register(mercurius, { allowBatchedQueries: true, validationRules: alias });
}`),
    [5, 7],
  );
});

test('evaluates literal comparisons and keeps unresolved logical flags unknown', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const one = 1;
const two = 2;
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: one === two });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: true !== true });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: one >= two });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: one < two });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: opaque === two });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: !(flag && true) });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: flag || false });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: flag && false });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: !(flag || true) });`),
    [4, 5, 6, 11, 12],
  );
});
