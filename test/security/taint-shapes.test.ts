// Taint through array appends, getters and closures: each shape carries request data, and a
// sanitized or constant value in the same shape stays clean.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withContext, sinkArgument, stubs } from './helpers.js';
import type { SourceFile } from 'typescript';
import type { SecurityRuleContext, SinkKind } from '../../lib/shared/types.js';

const sinkDeclaration = 'declare function sink(value: unknown): void;';
const cleanDeclaration = 'declare function clean(value: unknown): string;';

function traced(source: string, sinkKind: SinkKind = 'shell') {
  return withContext(source, stubs.express, (context: SecurityRuleContext, sourceFile: SourceFile) =>
    context.taint.trace(sinkArgument(sourceFile), sinkKind),
  );
}

function route(body: string, preamble = '') {
  return [
    "import express from 'express';",
    sinkDeclaration,
    cleanDeclaration,
    preamble,
    'const app = express();',
    `app.get('/items', (req, res) => { ${body} });`,
  ].join('\n');
}

function assertTraced(source: string, hops = 0) {
  const result = traced(source);
  assert.ok(result, 'expected a trace');
  assert.equal(result.label, 'req.query.id');
  assert.equal(result.hops, hops);
}

test('a closure captures a factory argument even when its call overlaps the factory offsets in another file', () => {
  const source = route(
    'outer(req.query.id);',
    [
      "import { make } from './make.js';",
      'function outer(input: string) { middle(input); }',
      'function middle(input: string) { inner(input); }',
      'function inner(input: string) { const read = make(input); sink(read()); }',
    ].join('\n'),
  );
  const factory = 'export function make(value: string) { /*' + 'padding'.repeat(50) + '*/ return () => value; }';
  const result = withContext(source, { ...stubs.express, 'make.ts': factory }, (context, file) =>
    context.taint.trace(sinkArgument(file), 'shell'),
  );
  assert.equal(result?.label, 'req.query.id');
  assert.equal(result?.hops, 3);
});

test('elements pushed in a loop taint the joined array', () => {
  assertTraced(
    route(
      "const parts: string[] = []; for (const token of String(req.query.id).split(',')) { parts.push(token); } sink('echo ' + parts.join(','));",
    ),
  );
  assertTraced(
    route(
      "const pending = String(req.query.id).split(','); const collected: string[] = []; while (pending.length) { collected.push(pending.shift() ?? ''); } sink(collected.join(','));",
    ),
  );
  assertTraced(route("let parts: string[] = []; parts.unshift(String(req.query.id)); sink(parts.join(' '));"));
});

test('appends after reassignment use the replacement array and its own literal indexes', () => {
  assertTraced(route("let parts: string[] = []; parts = []; parts.push(String(req.query.id)); sink(parts.join(','));"));
  assertTraced(route("let parts = ['fixed']; parts = []; parts.push(String(req.query.id)); sink(parts[0]);"));
  const fixed = route("let parts: string[] = []; parts = ['fixed']; parts.push(String(req.query.id)); sink(parts[0]);");
  assert.equal(traced(fixed), undefined);
  const reset = route("let parts: string[] = []; parts.push(String(req.query.id)); parts = []; sink(parts.join(','));");
  assert.equal(traced(reset), undefined);
});

test('a sanitized, constant or later push leaves the array clean', () => {
  const sanitized = route(
    "const parts: string[] = []; for (const token of String(req.query.id).split(',')) { parts.push(clean(token)); } sink(parts.join(','));",
  );
  assert.equal(traced(sanitized), undefined);
  assert.equal(traced(route("const parts = ['ls']; parts.push('-la'); sink(parts.join(' '));")), undefined);
  const afterUse = route("const parts: string[] = []; sink(parts.join(' ')); parts.push(String(req.query.id));");
  assert.equal(traced(afterUse), undefined);
  const otherArray = route(
    "const parts: string[] = []; const values: string[] = []; values.push(String(req.query.id)); parts.push('?'); sink(parts.join(','));",
  );
  assert.equal(traced(otherArray), undefined);
});

test('an object literal getter returns its captured request data', () => {
  assertTraced(
    route("const input = req.query.id || ''; const payload = { get value() { return input; } }; sink(payload.value);"),
  );
  const sanitized = route(
    "const input = req.query.id || ''; const payload = { get value() { return clean(input); } }; sink(payload.value);",
  );
  assert.equal(traced(sanitized), undefined);
  assert.equal(traced(route("const payload = { get value() { return 'ls'; } }; sink(payload.value);")), undefined);
});

test('instance fields ignore static initializers and uncertain constructor positions', () => {
  assert.equal(
    traced(route("class Box { static value = req.body.value; value = 'local'; } sink(new Box().value);")),
    undefined,
  );
  const box = 'class Box { constructor(public key: string, public value: string, public extra: string) {} }';
  assert.equal(
    traced(route("const fixed = ['first', 'second']; sink(new Box(...fixed, req.body.value).value);", box)),
    undefined,
  );
});

test('a class getter and field read the constructor argument of an instance created in view', () => {
  const box =
    'class Box { constructor(private input: string, readonly fixed: string) {} get value() { return this.input.trim(); } get safe() { return clean(this.input); } }';
  assertTraced(route("const box = new Box(String(req.query.id), 'ls'); sink(box.value);", box));
  assertTraced(route("sink(new Box(String(req.query.id), 'ls').input);", box));
  assert.equal(traced(route("const box = new Box(String(req.query.id), 'ls'); sink(box.safe);", box)), undefined);
  assert.equal(traced(route("const box = new Box('ls', String(req.query.id)); sink(box.value);", box)), undefined);
  assert.equal(traced(route("const box = new Box(String(req.query.id), 'ls'); sink(box.fixed);", box)), undefined);
  const assigned =
    'class Holder { input: string; constructor(raw: string) { this.input = raw; this.input = clean(this.input); } get value() { return this.input; } }';
  assert.equal(
    traced(route('const holder = new Holder(String(req.query.id)); sink(holder.value);', assigned)),
    undefined,
  );
  const raw =
    'class Holder { input: string; constructor(raw: string) { this.input = raw; } get value() { return this.input; } }';
  assertTraced(route('const holder = new Holder(String(req.query.id)); sink(holder.value);', raw), 1);
  const rewritten =
    'class Holder { input: string; constructor(raw: string) { this.input = raw; } reset() { this.input = "ls"; } get value() { return this.input; } }';
  assert.equal(
    traced(route('const holder = new Holder(String(req.query.id)); sink(holder.value);', rewritten)),
    undefined,
  );
});

test('a closure returns what it captured from the call that created it', () => {
  const capture = 'const capture = (value: string) => (): string => String(value).trim();';
  assertTraced(route('const read = capture(String(req.query.id)); const data = read(); sink(data);', capture));
  assertTraced(route('sink(capture(String(req.query.id))());', capture));
  assert.equal(
    traced(route("capture(String(req.query.id)); const read = capture('ls'); sink(read());", capture)),
    undefined,
  );
  const sanitizing = 'const capture = (value: string) => (): string => clean(value);';
  assert.equal(traced(route('const read = capture(String(req.query.id)); sink(read());', sanitizing)), undefined);
});

test('a closure that calls a sink with a captured request value is traced', () => {
  assertTraced(route('const input = String(req.query.id); const run = () => sink(input); run();'));
  assert.equal(traced(route('const input = clean(req.query.id); const run = () => sink(input); run();')), undefined);
});

test('an append in an uncalled function or before a reset leaves the array clean', () => {
  const unused = route(
    "const parts: string[] = []; function unused() { parts.push(String(req.query.id)); } sink(parts.join(''));",
  );
  assert.equal(traced(unused), undefined);
  const cleared = route(
    "const parts: string[] = []; parts.push(String(req.query.id)); parts.length = 0; sink(parts.join(''));",
  );
  assert.equal(traced(cleared), undefined);
  const spliced = route(
    "const parts: string[] = []; parts.push(String(req.query.id)); parts.splice(0); sink(parts.join(''));",
  );
  assert.equal(traced(spliced), undefined);
  assertTraced(
    route(
      "const parts: string[] = []; parts.length = 0; const input = String(req.query.id); ['a'].forEach(() => parts.push(input)); sink(parts.join(','));",
    ),
  );
});

test('a field write in a nested class, a deferred arrow or before an overwrite leaves the field clean', () => {
  const nested =
    "class Box { value = 'ls'; constructor(raw: string) { class Inner { value = ''; constructor() { this.value = raw; } } } }";
  assert.equal(traced(route('sink(new Box(String(req.query.id)).value);', nested)), undefined);
  const deferred =
    "class Box { value = 'ls'; update: () => void; constructor(raw: string) { this.update = () => { this.value = raw; }; } }";
  assert.equal(traced(route('sink(new Box(String(req.query.id)).value);', deferred)), undefined);
  const overwritten =
    "class Box { value: string; constructor(raw: string, flag: boolean) { this.value = raw; this.value = 'ls'; if (flag) this.value = 'pwd'; } }";
  assert.equal(traced(route('sink(new Box(String(req.query.id), true).value);', overwritten)), undefined);
  const conditional =
    "class Box { value: string; constructor(raw: string, flag: boolean) { this.value = 'ls'; if (flag) this.value = raw; } }";
  assertTraced(route('sink(new Box(String(req.query.id), true).value);', conditional), 1);
});

test('a nested function that shadows a constructor flag does not make the flag rebound', () => {
  const shadowed =
    "class Box { value = 'ls'; constructor(raw: string, flag: boolean) { function helper(flag: boolean) { return flag; } if (flag) this.value = raw; } }";
  assertClean(route('sink(new Box(String(req.query.id), false).value);', shadowed));
  const written =
    "class Box { value = 'ls'; constructor(raw: string, flag: boolean) { const enable = () => { flag = true; }; enable(); if (flag) this.value = raw; } }";
  assertTraced(route('sink(new Box(String(req.query.id), false).value);', written), 1);
});

test('a shadowing method still rebinds the flag through its computed key or parameter default', () => {
  const computedKey =
    "class Box { value = 'ls'; constructor(raw: string, flag: boolean) { const helper = { [(flag = true, 'reset')]() { const flag = false; return flag; } }; if (flag) this.value = raw; } }";
  assertTraced(route('sink(new Box(String(req.query.id), false).value);', computedKey), 1);
  const defaultValue =
    "class Box { value = 'ls'; constructor(raw: string, flag: boolean) { const helper = { reset(other = (flag = true)) { const flag = false; return flag; } }; helper.reset(); if (flag) this.value = raw; } }";
  assertTraced(route('sink(new Box(String(req.query.id), false).value);', defaultValue), 1);
});

test('an iterator callback on a provably empty array never appends', () => {
  const input = 'const input = String(req.query.id);';
  const finish = "const parts: string[] = []; source.forEach(() => parts.push(input)); sink(parts.join(','));";
  assertClean(route(`${input} const source: string[] = []; ${finish}`));
  assertClean(
    route(`${input} const parts: string[] = []; [].forEach(() => parts.push(input)); sink(parts.join(','));`),
  );
  assertTraced(route(`${input} const source: string[] = []; source.push('a'); ${finish}`));
  const escaping = 'declare function fill(items: string[]): void;';
  assertTraced(route(`${input} const source: string[] = []; fill(source); ${finish}`, escaping));
});

test('a field written or escaped outside the class leaves the instance untraced', () => {
  const box = 'class Box { constructor(public value: string) {} }';
  assertTraced(route('const box = new Box(String(req.query.id)); sink(box.value);', box));
  const written = route("const box = new Box(String(req.query.id)); box.value = 'ls'; sink(box.value);", box);
  assert.equal(traced(written), undefined);
  const destructured = route("const box = new Box(String(req.query.id)); [box.value] = ['ls']; sink(box.value);", box);
  assert.equal(traced(destructured), undefined);
  const escaped = route(
    'const box = new Box(String(req.query.id)); reset(box); sink(box.value);',
    `${box} declare function reset(target: Box): void;`,
  );
  assert.equal(traced(escaped), undefined);
});

test('a constructor field read by a closure resolves through the call that created it', () => {
  const capture =
    'class Box { value: string; constructor(value: string) { this.value = value; } } function capture(input: string) { const box = new Box(input); return () => box.value; }';
  assert.equal(
    traced(route("const safe = capture('fixed'); const other = capture(String(req.query.id)); sink(safe());", capture)),
    undefined,
  );
  assertTraced(route('const read = capture(String(req.query.id)); sink(read());', capture), 2);
});

// Compares only the label: a failing comparison of the whole result would render its AST nodes,
// whose parent links reach the entire program.
function assertClean(source: string) {
  assert.equal(traced(source)?.label, undefined);
}

// A self-read that re-entered the constructor once recursed until the call stack ran out. It reads
// what the constructor stored before that write.
test('a constructor that reads its own field terminates and reads the earlier value', { timeout: 10_000 }, () => {
  assertClean(
    route('sink(new Box().value);', "class Box { value = 'ls'; constructor() { this.value = this.value; } }"),
  );
  const trimmed =
    'class Box { value: string; constructor(raw: string) { this.value = raw; this.value = this.value.trim(); } }';
  assertTraced(route('sink(new Box(String(req.query.id)).value);', trimmed), 1);
  const property = 'class Box { constructor(public value: string) { this.value = this.value.trim(); } }';
  assertTraced(route('sink(new Box(String(req.query.id)).value);', property));
  const parameterFed = 'class Box { value: string; constructor(raw: string) { this.value = raw; } }';
  assertTraced(route('sink(new Box(String(req.query.id)).value);', parameterFed), 1);
});

test('a compound or update write in a method leaves the constructor field untraced', () => {
  const reset = "class Box { constructor(public value: string) {} reset() { this.value &&= 'ls'; } }";
  assertClean(route('const box = new Box(String(req.query.id)); box.reset(); sink(box.value);', reset));
  const counted = 'class Box { constructor(public value: string) {} bump() { this.value++; } }';
  assertClean(route('const box = new Box(String(req.query.id)); sink(box.value);', counted));
  const unwritten = 'class Box { constructor(public value: string) {} read() { return this.value; } }';
  assertTraced(route('const box = new Box(String(req.query.id)); sink(box.value);', unwritten));
});

test('a push leaves the array literal elements it does not reach clean', () => {
  assertClean(route("const parts: string[] = ['ls']; parts.push(String(req.query.id)); sink(parts[0]);"));
  assertTraced(route("const parts: string[] = ['ls']; parts.push(String(req.query.id)); sink(parts[1]);"));
  assertTraced(route("const parts: string[] = ['ls']; parts.unshift(String(req.query.id)); sink(parts[0]);"));
  assertTraced(route("const parts: string[] = ['ls']; parts.push(String(req.query.id)); sink(parts.join(' '));"));
});

test('a callback that is not run in place, or runs after a suspension, leaves the array clean', () => {
  const thisArgument = route(
    "const parts: string[] = []; const input = String(req.query.id); ['a'].forEach(() => {}, function () { parts.push(input); }); sink(parts.join(''));",
  );
  assertClean(thisArgument);
  const customMap = route(
    "const parts: string[] = []; const input = String(req.query.id); store.map(() => parts.push(input)); sink(parts.join(''));",
    'declare const store: { map(callback: () => void): void };',
  );
  assertClean(customMap);
  const asynchronous = route(
    "const parts: string[] = []; const input = String(req.query.id); [1].map(async () => { await Promise.resolve(); parts.push(input); }); sink(parts.join(''));",
  );
  assertClean(asynchronous);
  assertTraced(
    route(
      "const parts: string[] = []; const input = String(req.query.id); ['a'].map(() => parts.push(input)); sink(parts.join(''));",
    ),
  );
});

test('a popped append or a quoted literal index leaves the array clean', () => {
  assertClean(
    route("const parts: string[] = []; parts.push(String(req.query.id)); parts.pop(); sink(parts.join(''));"),
  );
  assertClean(
    route("const parts: string[] = []; parts.push(String(req.query.id)); parts.shift(); sink(parts.join(''));"),
  );
  assertClean(route("const parts: string[] = ['ls']; parts.push(String(req.query.id)); sink(parts['0']);"));
  assertTraced(route("const parts: string[] = ['ls']; parts.push(String(req.query.id)); sink(parts['1']);"));
  assertTraced(route("const parts: string[] = ['ls']; parts.push(String(req.query.id)); sink(parts['01']);"));
});

test('a branch the creating call disables stores nothing in the field', () => {
  const conditional =
    "class Box { value: string; constructor(raw: string, flag: boolean) { this.value = 'ls'; if (flag) this.value = raw; } }";
  assertClean(route('sink(new Box(String(req.query.id), false).value);', conditional));
  const negated =
    "class Box { value: string; constructor(raw: string, flag: boolean) { this.value = 'ls'; if (!flag) {} else { this.value = raw; } } }";
  assertClean(route('sink(new Box(String(req.query.id), false).value);', negated));
  const reassigned =
    "class Box { value: string; constructor(raw: string, flag: boolean) { this.value = 'ls'; flag = !flag; if (flag) this.value = raw; } }";
  assertTraced(route('sink(new Box(String(req.query.id), false).value);', reassigned), 1);
});

test('a method that destructures into a field or passes `this` leaves the field untraced', () => {
  const destructured = "class Box { constructor(public value: string) {} reset() { [this.value] = ['ls']; } }";
  assertClean(route('const box = new Box(String(req.query.id)); box.reset(); sink(box.value);', destructured));
  const assigned =
    'class Box { constructor(public value: string) {} reset(patch: { value: string }) { Object.assign(this, patch); } }';
  assertClean(
    route("const box = new Box(String(req.query.id)); box.reset({ value: 'ls' }); sink(box.value);", assigned),
  );
});

test('rebinding a field with `this.x = this.x.bind(this)` keeps the constructor field traced', () => {
  const rebound =
    'class Box { value: any; constructor(raw: string) { this.value = raw; this.value = this.value.bind(this); } }';
  assertTraced(route('sink(new Box(String(req.query.id)).value);', rebound), 1);
  const foreign =
    'class Box { value: any; constructor(raw: string) { this.value = raw; this.value = helper.bind(this); } }';
  assertClean(route('sink(new Box(String(req.query.id)).value);', foreign));
  const handlerBind =
    'class Box { value: any; handle() {} constructor(raw: string) { this.value = raw; this.handle = this.handle.bind(this); } }';
  assertTraced(route('sink(new Box(String(req.query.id)).value);', handlerBind), 1);
  const customBind =
    'class Binder { bind(self: unknown) { return self; } } class Box { value: Binder; constructor(raw: string) { this.value = new Binder(); this.value = this.value.bind(this); } }';
  assertClean(route('sink(new Box(String(req.query.id)).value);', customBind));
});

test('a closure whose creating call is not in view does not read another call', () => {
  const capture = 'const capture = (value: string) => (): string => String(value).trim();';
  assertClean(route("let safe = capture('ls'); const other = capture(String(req.query.id)); sink(safe());", capture));
  const aliased =
    "const first = capture('ls'); const safe = first; const other = capture(String(req.query.id)); sink(safe());";
  assertClean(route(aliased, capture));
  assertTraced(route('const first = capture(String(req.query.id)); const read = first; sink(read());', capture));
});

test('an instance created without parentheses reads its default constructor argument', () => {
  const box =
    'const input = String(req.query.id); class Box { value: string; constructor(raw: string = input) { this.value = raw; } } sink((new Box).value);';
  assertTraced(route(box), 1);
});

// Two instances whose constructor reads the other's field once re-entered without bound.
test('constructors that read each other through alternating instances terminate', { timeout: 10_000 }, () => {
  const alternating =
    'function example(choose: boolean) { class Box { value: string; constructor() { this.value = choose ? left.value : right.value; } } const left = new Box(); const right = new Box(); sink(left.value); } example(true);';
  assertClean(route(alternating));
});
