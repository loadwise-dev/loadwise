import assert from 'node:assert/strict';
import test from 'node:test';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as phase5Rules from '../../lib/security/phase5-rules.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import { withProgram } from '../performance/helpers.js';
import { sourceFileEndingWith } from '../types/program-files.js';

const collectPhase5SecurityFindings = createAnalyzer([phase5Rules]);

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

test('reads computed own properties and known batching flags without trusting prototypes', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const enabled = !false;
app.register(mercurius, { ['__proto__']: null, allowBatchedQueries: true });
app.register(mercurius, { __proto__: { queryDepth: 5 }, allowBatchedQueries: true });
app.register(mercurius, { allowBatchedQueries: enabled });
app.register(mercurius, { allowBatchedQueries: flag });
app.register(mercurius, { allowBatchedQueries: false });`),
    [3, 5],
  );
});

test('evaluates signed, BigInt and coerced primitive persisted flags', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: -1 === 1 });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: -1n >= 0n });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: 1 == '2' });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: 1 != '1' });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: 1n == '1' });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: 1n == '1.5' });`),
    [2, 3, 4, 5, 7],
  );
});

test('reads local plain validation functions without trusting opaque factories', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const normalize = () => ({});
const rules = [normalize];
app.register(mercurius, { allowBatchedQueries: true, validationRules: rules });
const opaque = createRule();
const unknownRules = [opaque];
app.register(mercurius, { allowBatchedQueries: true, validationRules: unknownRules });`),
    [4],
  );
});

test('reads single-use const spreads while leaving escaped objects and getters opaque', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const absent = { queryDepth: null };
app.register(mercurius, { allowBatchedQueries: true, ...absent });
const depth = { queryDepth: 5 };
app.register(mercurius, { allowBatchedQueries: true, ...depth });
const changed = { queryDepth: null };
mutateOptions(changed);
app.register(mercurius, { allowBatchedQueries: true, ...changed });
const getter = { queryDepth: null, get other() { this.queryDepth = 5; return true; } };
app.register(mercurius, { allowBatchedQueries: true, ...getter });`),
    [3],
  );
});

test('keeps recall for mixed literal flags, null prototypes and empty validation spreads', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: 3 < '2' });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: 1 < '2' });
app.register(mercurius, { allowBatchedQueries: true, __proto__: null });
app.register(mercurius, { allowBatchedQueries: true, __proto__: { queryDepth: 3 } });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [...[]] });
const empty = [];
app.register(mercurius, { allowBatchedQueries: true, validationRules: [...empty] });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [...dynamicRules] });`),
    [2, 4, 6, 8],
  );
});

test('reads stable function declaration references in local validation arrays', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
function normalize() { return {}; }
const rules = [normalize];
app.register(mercurius, { allowBatchedQueries: true, validationRules: rules });
function mutable() { return {}; }
mutable = buildRule();
const changed = [mutable];
app.register(mercurius, { allowBatchedQueries: true, validationRules: changed });`),
    [4],
  );
});

test('resolves prototype options, ignores setter-only limits, and ignores type-only option references', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
app.register(mercurius, { __proto__: { allowBatchedQueries: true } });
app.register(mercurius, { __proto__: { allowBatchedQueries: true, queryDepth: 5 } });
app.register(mercurius, { __proto__: { allowBatchedQueries: true }, allowBatchedQueries: false });
app.register(mercurius, { __proto__: { queryDepth: 5 }, queryDepth: undefined, allowBatchedQueries: true });
app.register(mercurius, { __proto__: externalProto, allowBatchedQueries: true });
app.register(mercurius, { allowBatchedQueries: true, set queryDepth(_v: number) {} });
app.register(mercurius, { allowBatchedQueries: true, set onlyPersisted(_v: boolean) {} });
app.register(mercurius, { allowBatchedQueries: true, set validationRules(_v: unknown[]) {} });
app.register(mercurius, { allowBatchedQueries: true, get queryDepth() { return 5; } });
const options = { allowBatchedQueries: true };
type Options = typeof options;
type BatchFlag = typeof options.allowBatchedQueries;
app.register(mercurius, options);`),
    [2, 5, 7, 8, 9, 14],
  );
});

test('treats validation functions with unresolved calls as opaque while still reporting inert functions', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import limit from 'graphql-depth-limit';
function install(check: (ctx: unknown) => unknown) {
  const rules = [ctx => check(ctx)];
  app.register(mercurius, { allowBatchedQueries: true, validationRules: rules });
  app.register(mercurius, { allowBatchedQueries: true, validationRules: [ctx => check(ctx)] });
  function forward(ctx: unknown) { return check(ctx); }
  const wrapped = [forward];
  app.register(mercurius, { allowBatchedQueries: true, validationRules: wrapped });
}
install(limit(5));
const inert = [() => ({})];
app.register(mercurius, { allowBatchedQueries: true, validationRules: inert });`),
    [13],
  );
});

test('reports a setter-only own depth above a readable prototype depth', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
app.register(mercurius, { __proto__: { queryDepth: 5 }, allowBatchedQueries: true, set queryDepth(_v: number) {} });
const proto = { queryDepth: 5 };
app.register(mercurius, { __proto__: proto, allowBatchedQueries: true, set queryDepth(_v: number) {} });
app.register(mercurius, { __proto__: { queryDepth: 5 }, allowBatchedQueries: true });`),
    [2, 4],
  );
});

test('requires a validation function to apply a limit instead of mentioning one', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import limit from 'graphql-depth-limit';
declare const depthLimit: (n: number) => (ctx: unknown) => unknown;
function mentionsInMessage() { return { message: 'query depth exceeded' }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [mentionsInMessage] });
function mentionsInComment() { /* depth limit below */ return {}; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [mentionsInComment] });
function mentionsImport() { return limit; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [mentionsImport] });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [() => ({ message: 'cost exceeded' })] });
function appliesImported(ctx: unknown) { return limit(5)(ctx); }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [ctx => appliesImported(ctx)] });
function appliesNamed(ctx: unknown) { return depthLimit(5)(ctx); }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [appliesNamed] });`),
    [5, 7, 9, 10],
  );
});

test('reports primitive prototypes, non-finite depths, and local inert helper calls', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import limit from 'graphql-depth-limit';
const undefProto = undefined;
app.register(mercurius, { allowBatchedQueries: true, __proto__: undefined });
app.register(mercurius, { allowBatchedQueries: true, __proto__: undefProto });
app.register(mercurius, { allowBatchedQueries: true, __proto__: 42 });
app.register(mercurius, { allowBatchedQueries: true, queryDepth: Infinity });
app.register(mercurius, { allowBatchedQueries: true, queryDepth: Number.POSITIVE_INFINITY });
app.register(mercurius, { allowBatchedQueries: true, queryDepth: NaN });
app.register(mercurius, { allowBatchedQueries: true, queryDepth: 0 });
app.register(mercurius, { allowBatchedQueries: true, queryDepth: 5 });
function inertHelper() { return {}; }
const arrowHelper = () => ({});
app.register(mercurius, { allowBatchedQueries: true, validationRules: [() => inertHelper()] });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [() => arrowHelper()] });
function depthHelper(ctx: unknown) { return limit(5)(ctx); }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [ctx => depthHelper(ctx)] });`),
    [4, 5, 6, 7, 8, 9, 10, 14, 15],
  );
});

test('terminates on self-referencing prefix-unary constants', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const depth: number = -depth;
app.register(mercurius, { allowBatchedQueries: true, queryDepth: depth });
const negDepth = -5;
app.register(mercurius, { allowBatchedQueries: true, queryDepth: negDepth });`),
    [5],
  );
});

test('keeps unreadable returned visitor callbacks opaque while still reporting inert visitors', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import { depthVisitor, DEPTH_MESSAGE } from './depth-limit.js';
function depthRule() {
  return { Field: depthVisitor };
}
app.register(mercurius, { allowBatchedQueries: true, validationRules: [depthRule] });
const arrowRule = () => ({ Field: depthVisitor });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [arrowRule] });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [() => ({ Field: depthVisitor })] });
const Field = depthVisitor;
function shorthandRule() { return { Field }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [shorthandRule] });
function inertCallback() {}
function wrapsInert() { return { Field: inertCallback }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [wrapsInert] });
function emptyVisitor() { return {}; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [emptyVisitor] });
function messageOnly() { return { message: DEPTH_MESSAGE }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [messageOnly] });
function returnsRule() { return depthVisitor; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [returnsRule] });`),
    [15, 17, 19, 21],
  );
});

test('resolves deep single-use option aliases, Number.NaN persisted flags, opaque inline rules, and overwritten setters', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
const opt1 = { allowBatchedQueries: true };
const opt2 = opt1;
const opt3 = opt2;
const opt4 = opt3;
const opt5 = opt4;
app.register(mercurius, opt5);
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: Number.NaN });
app.register(mercurius, { allowBatchedQueries: true, onlyPersisted: Number.POSITIVE_INFINITY });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [getRule()] });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [opaqueValidator] });
app.register(mercurius, { set queryDepth(_v: number) {}, queryDepth: undefined, allowBatchedQueries: true });`),
    [7, 8, 12],
  );
});

test('recognizes Enter/Leave, nested node-kind, method, accessor and spread visitor callbacks', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import { depthVisitor, checkDepth } from './depth-limit.js';
function nodeKindRule() { return { Field: { enter: depthVisitor } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [nodeKindRule] });
function leaveRule() { return { Field: { leave: depthVisitor } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [leaveRule] });
const enterRule = () => ({ enter: depthVisitor });
app.register(mercurius, { allowBatchedQueries: true, validationRules: [enterRule] });
function methodRule() { return { Field() { return checkDepth(); } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [methodRule] });
function accessorRule() { return { get Field() { return depthVisitor; } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [accessorRule] });
const visitor = { Field: depthVisitor };
function spreadRule() { return { ...visitor }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [spreadRule] });
function opaqueSpreadRule() { return { ...externalVisitor }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [opaqueSpreadRule] });
function inertCallback() {}
function nestedInert() { return { Field: { enter: inertCallback } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [nestedInert] });
function nestedMessage() { return { Field: { message: depthVisitor } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [nestedMessage] });
function messageObject() { return { message: { enter: depthVisitor } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [messageObject] });
function emptySpread() { return { ...{} }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [emptySpread] });`),
    [20, 22, 24, 26],
  );
});

test('counts a nested helper only when the validation function invokes it', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import limit from 'graphql-depth-limit';
import { depthVisitor } from './depth-limit.js';
function uncalled() {
  function unused() { return limit(5); }
  return {};
}
app.register(mercurius, { allowBatchedQueries: true, validationRules: [uncalled] });
function called() {
  function applied() { return limit(5); }
  return applied();
}
app.register(mercurius, { allowBatchedQueries: true, validationRules: [called] });
function uncalledVisitor() {
  const unused = () => ({ Field: depthVisitor });
  return {};
}
app.register(mercurius, { allowBatchedQueries: true, validationRules: [uncalledVisitor] });`),
    [8, 18],
  );
});

test('keeps a getter body and the calls it makes opaque while reporting inert getters', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import { depthVisitor, makeDepthVisitor } from './depth-limit.js';
declare const context: { getType(): unknown };
function getterFactoryRule() { return { get Field() { return makeDepthVisitor(context); } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [getterFactoryRule] });
function makeLocalVisitor() { return { Field: depthVisitor }; }
function getterLocalFactoryRule() { return { get Field() { return makeLocalVisitor(); } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [getterLocalFactoryRule] });
function inertCallback() {}
function getterCallRule() { return { get Field() { context.getType(); return inertCallback; } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [getterCallRule] });
function getterInertRule() { return { get Field() { return inertCallback; } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [getterInertRule] });
function getterEmptyRule() { return { get Field() { return {}; } }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [getterEmptyRule] });`),
    [13, 15],
  );
});

test('resolves computed visitor keys through local constants and ignores readable data keys', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import { depthVisitor } from './depth-limit.js';
const nodeKind = 'Field';
function computedNodeKind() { return { [nodeKind]: depthVisitor }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [computedNodeKind] });
const genericKey = 'enter';
function computedGeneric() { return { [genericKey]: depthVisitor }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [computedGeneric] });
const dataKey = 'message';
function computedMessage() { return { [dataKey]: depthVisitor }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [computedMessage] });
function computedInert() { const key = 'Field'; return { [key]: inertCallback }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [computedInert] });
function inertCallback() {}
function computedEmpty() { const key = 'Field'; return { [key]: {} }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [computedEmpty] });`),
    [11, 13, 16],
  );
});

test('resolves a readable spread and a called helper by the callbacks they supply', () => {
  assert.deepEqual(
    findingLines(`import mercurius from 'mercurius';
import { depthVisitor } from './depth-limit.js';
function inertCallback() {}
const inertVisitor = { Field: inertCallback };
function spreadInertRule() { return { ...inertVisitor }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [spreadInertRule] });
const limitVisitor = { Field: depthVisitor };
function spreadLimitRule() { return { ...limitVisitor }; }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [spreadLimitRule] });
function inertHelper() { return {}; }
function callsInertHelper() { return inertHelper(); }
app.register(mercurius, { allowBatchedQueries: true, validationRules: [callsInertHelper] });`),
    [6, 12],
  );
});
