import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

test('unbounded-promise-all recognizes a static global member with aliased request data', () => {
  const source = `export async function loadLabels(
    request: { body: { labels: string[] } },
    loadLabel: (label: string) => Promise<string>,
  ) {
    const { labels } = request.body;
    const selected = labels;
    return (Promise)['all'](selected.map((label) => loadLabel(label)));
  }`;
  assert.equal(lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all').length, 1);
});

test('unbounded-promise-all leaves locally shadowed Promise implementations alone', () => {
  const source = `export function collect(Promise: { all: (values: string[]) => string[] }, values: string[]) {
    return Promise.all(values);
  }`;
  assert.equal(lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all').length, 0);
});

test('unbounded-promise-all follows collection receivers and ignores callback captures', () => {
  const source = `export function collect(
    request: { body: { labels: string[]; token: string } },
    loadLabel: (label: string, token: string) => Promise<string>,
  ) {
    const { labels, token } = request.body;
    const fixed = ['one', 'two'];
    const bounded = Promise.all(fixed.map((label) => loadLabel(label, token)));
    const dynamic = Promise.all(labels.filter(Boolean)['map']((label) => loadLabel(label, token)));
    return { bounded, dynamic };
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [8],
  );
});

test('unbounded-promise-all follows reordering methods and only open-ended slices', () => {
  const source = `export function collect(
    request: { body: { labels: SortableLabels; token: string } },
    loadLabel: (label: string, token: string) => Promise<string>,
  ) {
    const { labels, token } = request.body;
    const load = (label: string) => loadLabel(label, token);
    Promise.all(labels.sort().reverse().map(load));
    Promise.all(labels.toSorted().toReversed().map(load));
    Promise.all(labels.slice(0, 3).sort().map(load));
    Promise.all(labels.slice(-3).map(load));
    Promise.all(labels.slice(1).map(load));
    Promise.all(['one', 'two'].sort((first, second) => (first + token).localeCompare(second)).map(load));
    Promise.all(labels.slice(0, -1).map(load));
    Promise.all(labels.slice(0, undefined).map(load));
    Promise.all(labels.slice(-3, -1).map(load));
    Promise.all(labels.slice(0, -0.5).map(load));
    const withCap = (undefined: number) => Promise.all(labels.slice(0, undefined).map(load));
    return withCap(3);
  }
  type SortableLabels = string[] & { toSorted(): SortableLabels; toReversed(): SortableLabels };`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7, 8, 11, 13, 14],
  );
});

test('unbounded-promise-all tracks split and parsed request collections', () => {
  const source = `export async function collect(
    request: { query: { labels: string }; json(): Promise<{ labels: string[] }> },
    loadLabel: (label: string) => Promise<string>,
  ) {
    const { labels } = await request.json();
    Promise.all(request.query.labels.split(',').map(loadLabel));
    Promise.all(labels.map(loadLabel));
    Promise.all(request.query.labels.split(',', 3).map(loadLabel));
    Promise.all('one,two'.split(',').map(() => loadLabel(request.query.labels)));
    Promise.all(request.query.labels.split(undefined!).map(loadLabel));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [6, 7],
  );
});

test('unbounded-promise-all follows a constant alias of the actual undefined split separator', () => {
  const source = `export function collect(
    request: { query: { labels: string } },
    loadLabel: (label: string) => Promise<string>,
  ) {
    const missing = undefined;
    const separator = missing;
    Promise.all(request.query.labels.split(separator!).map(loadLabel));
    const collectWithSeparator = (undefined: string) => {
      const localSeparator = undefined;
      return Promise.all(request.query.labels.split(localSeparator).map(loadLabel));
    };
    return collectWithSeparator(',');
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [10],
  );
});

test('unbounded-promise-all leaves a fresh literal alias quiet and reports an alias that can grow', () => {
  const source = `export function collect(request: { body: { jobs: Promise<number>[] } }) {
    const fixed = [Promise.resolve(1)];
    Promise['all'](fixed);
    const dynamic = request.body.jobs;
    Promise['all'](dynamic);
    const grown = [Promise.resolve(1)];
    grown.push(...request.body.jobs);
    Promise['all'](grown);
    const earlier = [Promise.resolve(1)];
    const wrapped = (earlier.push(...request.body.jobs), Promise['all'](earlier));
    const capped = request.body.jobs;
    capped.splice(3);
    Promise.all(capped);
    return wrapped;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 8, 10],
  );
});

test('small imported key tables and injected service lists retain a review note', () => {
  const source = `import { keys, records } from './config';
    import { Inject } from '@nestjs/common';
    class Reporter {
      constructor(@Inject('Reporters') private services: Service[], private input: Service[]) {}
      start() {
        const reports = this.services.map(service => service.run());
        const tasks = this.input.map(item => item.run());
        const config = keys.map(key => run(key));
        const results = records.map(row => run(row));
        Promise.all(reports);
        Promise.all(tasks);
        Promise.all(config);
        Promise.all(results);
      }
    }`;
  const findings = lint(source, {
    'config.ts': "export const keys = ['day', 'week']; export const records = getRecords();",
  }).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map(({ contextualReason }) => !!contextualReason),
    [true, false, true, false],
  );
});

test('queued batches retain the pending memory warning regardless of queue implementation or alias writes', () => {
  const source = `import PQueue from 'p-queue';
    function send(_item: string) { return Promise.resolve(); }
    const queue = new PQueue({concurrency: 2});
    async function submit(items: string[]) {
      const jobs = [];
      for (const item of items) {
        jobs.push(queue.add(() => send(item)));
      }
      await Promise.all(jobs);
    }`;
  const lookalike = source
    .replace(
      "import PQueue from 'p-queue';",
      `class PQueue {
      constructor(public options: { concurrency: number }) {}
      addTask(task: () => Promise<void>) { return task(); }
    }`,
    )
    .replace('queue.add(', 'queue.addTask(');
  for (const candidate of [
    lookalike,
    source,
    source.replace('const jobs', 'let jobs'),
    source.replace('const jobs = [];', 'const jobs = [queue.add(() => send("seed"))];'),
    lookalike.replace('const jobs', 'const options = queue.options; options.concurrency = Infinity; const jobs'),
    source.replace('const jobs', 'const alias = queue; alias.concurrency = Infinity; const jobs'),
    lookalike.replace('concurrency: 2', 'concurrency: Infinity'),
    lookalike.replace('const jobs', 'queue.options.concurrency = Infinity; const jobs'),
    lookalike.replace('queue.addTask(() => send(item))', 'send(item)'),
    lookalike.replace('await Promise.all', 'jobs.push(send("extra")); await Promise.all'),
    lookalike.replace('jobs.push', 'const queue = new PQueue({concurrency: 2}); jobs.push'),
  ]) {
    const warnings = lint(candidate).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
    assert.equal(warnings.length, 1);
    assert.equal(warnings[0].contextualReason, undefined);
    assert.match(warnings[0].message, /pending promise/);
  }
});

test('guarded drains distinguish waiting on a batch from scheduling new tasks', () => {
  const source = `async function stop(state: { pending: Set<Promise<void>>; workers: Promise<void>[] }) {
    if (state?.pending?.size) { await Promise.all(state.pending); }
    if (state.workers) await Promise.all(state.workers);
    if (state.workers) await Promise.all(state.pending);
    await Promise.all(state.workers);
  }`;
  const findings = lint(source).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map(({ contextualReason }) => !!contextualReason),
    [true, true, false, false],
  );
});

test('a fixed startup list may have optional pushes inside an immediate factory and try block', () => {
  const source = `async function start(input: Promise<void>[], skip: boolean) {
    const jobs = (() => {
      if (skip) return [];
      const tasks = [work()];
      if (enabled) tasks.push(work());
      return tasks;
    })();
    try { if (enabled) jobs.push(work()); await Promise.all(jobs); } catch { throw new Error(); }
  }`;
  const findings = (input: string) => lint(input).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
  assert.deepEqual(findings(source), []);
  assert.equal(findings(source.replace('return [];', 'return input;')).length, 1);
  assert.equal(findings(source.replace('if (enabled) tasks', 'while (enabled) tasks')).length, 1);
});

test('unbounded-promise-all accepts fixed local appends and retains potentially growing lists', () => {
  const source = `export function collect(
    condition: boolean,
    work: Promise<number>,
    input: Promise<number>[],
    expose: (promises: Promise<number>[]) => void,
  ) {
    const bounded: Promise<number>[] = [];
    if (condition) {
      bounded.push(work, work, work);
    } else {
      bounded.push(work, work, work);
    }
    void Promise.all(bounded).finally(() => {});

    const spread: Promise<number>[] = [];
    if (condition) spread.push(...input);
    Promise.all(spread);

    const loop: Promise<number>[] = [];
    for (const task of input) loop.push(task);
    Promise.all(loop);

    const callback: Promise<number>[] = [];
    input.forEach((task) => callback.push(task));
    Promise.all(callback);

    const exposed: Promise<number>[] = [];
    expose(exposed);
    exposed.push(work);
    Promise.all(exposed);

    const many: Promise<number>[] = [];
    many.push(work, work, work, work, work);
    many.push(work, work, work, work, work);
    Promise.all(many);
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  const lines = source.split('\n');
  assert.deepEqual(
    findings.map(({ line }) => {
      assert.ok(line !== undefined);
      return lines[line - 1].trim();
    }),
    [
      'Promise.all(spread);',
      'Promise.all(loop);',
      'Promise.all(callback);',
      'Promise.all(exposed);',
      'Promise.all(many);',
    ],
  );
});

test('unbounded-promise-all skips empty flatMap output but reports per-item work', () => {
  const source = `export function collect(
    request: { body: { labels: string[] } },
    load: (label: string) => Promise<string>,
  ) {
    const { labels } = request.body;
    Promise.all(labels.flatMap(() => []));
    Promise.all(labels.flatMap(() => { return []; }));
    Promise.all(labels.flatMap(load));
    Promise.all(labels.flatMap(async () => []));
    Promise.all(labels.map(load).flatMap(() => []));
    Promise.all(Array.from(labels, load).flatMap(() => []));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [8, 9, 10, 11],
  );
});

test('unbounded-promise-all classifies a single argument spread from a literal', () => {
  const source = `export function collect(
    request: { body: { jobs: Promise<number>[] } },
    unknownArgs: readonly [Promise<number>[]],
  ) {
    Promise.all(...([[Promise.resolve(1)]] as const));
    Promise.all(...([request.body.jobs] as const));
    Promise.all(...unknownArgs);
    const fixed = [Promise.resolve(1)];
    Promise.all(...([fixed] as const));
    const capped = request.body.jobs;
    capped.splice(3);
    Promise.all(...([capped] as const));
    const grown = [Promise.resolve(1)];
    Promise.all(...([(grown.push(...request.body.jobs), grown)] as const));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [6, 7, 14],
  );
});

test('unbounded-promise-all tracks flatMap expansion without treating every callback use as expansion', () => {
  const source = `export function collect(
    request: { body: { labels: string[]; token: string } },
    loadLabel: (label: string) => Promise<string>,
  ) {
    Promise.all([0].flatMap(() => request.body.labels.map(loadLabel)));
    Promise.all([0].flatMap(() => { return request.body.labels; }).map(loadLabel));
    Promise.all([0].flatMap(() => request.body.token).map(loadLabel));
    Promise.all([0].flatMap(() => [loadLabel(request.body.token)]));
    Promise.all([0].flatMap(() => {
      const expand = () => { return request.body.labels; };
      return [loadLabel(expand().join(','))];
    }));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 6],
  );
});

test('unbounded-promise-all keeps an explicitly truncated alias quiet', () => {
  const source = `export function collect(
    request: { body: { labels: string[]; extra: string[] } },
    loadLabel: (label: string) => Promise<string>,
  ) {
    const labels = request.body.labels;
    labels.splice(3);
    Promise.all(labels.map(loadLabel));
    const extra = request.body.extra;
    Promise.all(extra.map(loadLabel));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [9],
  );
});

test('unbounded-promise-all keeps a truncation proof only when the mapped array is read directly', () => {
  const source = `export async function collect(
    request: { body: { labels: string[]; extra: string[] } },
    loadLabel: (label: string) => Promise<string>,
  ) {
    const labels = request.body.labels;
    labels.splice(3);
    const bounded = await (Promise.all(labels.map(loadLabel)));
    labels.splice(3);
    const comma = (labels.push(...request.body.extra), Promise.all(labels.map(loadLabel)));
    labels.splice(3);
    const pair = [labels.push(...request.body.extra), Promise.all(labels.map(loadLabel))];
    labels.splice(3);
    const callback = Promise.all(labels.map((labels.push(...request.body.extra), loadLabel)));
    labels.splice(3);
    return Promise.all(labels.map(loadLabel));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [9, 11, 13],
  );
});

test('unbounded-promise-all follows array copies without treating fixed entries or mapper captures as sources', () => {
  const source = `export function collect(
    request: { body: { labels: string[]; token: string } },
    loadLabel: (label: string) => Promise<string>,
  ) {
    Promise.all(Array.from(request.body.labels, loadLabel));
    Promise.all([...request.body.labels].map(loadLabel));
    Promise.all(Array.from(['one'], () => loadLabel(request.body.token)));
    Promise.all([request.body.token].map(loadLabel));
    Promise.all([...['one'], request.body.token].map(loadLabel));
    const scoped = (Array: { from: (input: string[]) => Promise<string>[] }) =>
      Promise.all(Array.from(request.body.labels));
    return scoped;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 6],
  );
});

test('unbounded-promise-all preserves declared finite readonly tuple bounds when copying arrays', () => {
  const source = `export function collect(
    request: { body: { coordinates: readonly [number, number]; variadic: readonly [number, ...number[]]; labels: number[]; mixed: { values: readonly [number, number] } | { values: number[] } } },
    lookup: (value: number) => Promise<string>,
  ) {
    Promise.all(Array.from(request.body.coordinates, lookup));
    Promise.all([...request.body.coordinates].map(lookup));
    Promise.all(Array.from(request.body.variadic, lookup));
    Promise.all([...request.body.labels].map(lookup));
    Promise.all(Array.from(request.body.labels as unknown as readonly [number, number], lookup));
    Promise.all(Array.from((request.body as unknown as { labels: readonly [number, number] }).labels, lookup));
    Promise.all(Array.from(request.body.mixed.values, lookup));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7, 8, 9, 10, 11],
  );
});

test('unbounded-promise-all keeps readonly tuple bounds through aliases and destructuring', () => {
  const source = `export function collect(
    request: { body: { pair: readonly [number, number]; jobs: readonly [Promise<number>]; labels: number[] } },
    lookup: (value: number) => Promise<string>,
  ) {
    const alias = request.body.pair;
    const again = alias;
    const { pair, jobs: renamed, labels } = request.body;
    Promise.all(again.map(lookup));
    Promise.all(pair.map(lookup));
    Promise.all(Array.from(alias, lookup));
    Promise.all([...pair].map(lookup));
    Promise.all(renamed);
    Promise.all(labels.map(lookup));
    const asserted = request.body.labels as unknown as readonly [number, number];
    Promise.all(asserted.map(lookup));
    Promise.all([...pair, ...labels].map(lookup));
    Promise.all(request.body.jobs);
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [13, 15, 16],
  );
});

test('unbounded-promise-all does not apply a tuple length to values read out of the tuple', () => {
  const source = `export function collect(
    request: { body: { batches: readonly [number[], number[]]; texts: readonly [string, string] } },
    load: (value: unknown) => Promise<unknown>,
  ) {
    Promise.all(request.body.batches[0].map(load));
    const first = request.body.batches[0];
    Promise.all(first.map(load));
    const { 0: head } = request.body.batches;
    Promise.all(head.map(load));
    Promise.all(request.body.texts[0].split(',').map(load));
    const { batches } = request.body;
    Promise.all(batches[0].map(load));
    Promise.all([...request.body.batches[0]].map(load));
    Promise.all(Array.from(head, load));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 7, 9, 10, 12, 13, 14],
  );
});

test('unbounded-promise-all does not treat a tuple receiver as bounded flatMap output', () => {
  const source = `export function collect(
    request: { body: { batches: readonly [number[], number[]]; pair: readonly [number, number]; groups: number[][] } },
    load: (value: unknown) => Promise<unknown>,
  ) {
    Promise.all(request.body.batches.flatMap((batch) => batch));
    Promise.all(request.body.batches.flatMap((batch) => batch.map(load)));
    Promise.all(request.body.pair.map((index) => request.body.groups[index]).flatMap((group) => group));
    const mapped = request.body.pair.map((index) => request.body.groups[index]);
    Promise.all(mapped.flatMap((group) => group));
    const flattened = request.body.batches.flatMap((batch) => batch);
    Promise.all(flattened.map(load));
    Promise.all(request.body.pair.flatMap(() => []));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5, 6, 7, 9, 11],
  );
});

test('unbounded-promise-all keeps a tuple bound through flatMap only for small literal results', () => {
  const source = `export function collect(
    request: { body: { pair: readonly [number, number]; groups: number[][]; labels: number[] } },
    load: (value: unknown) => Promise<unknown>,
  ) {
    Promise.all(request.body.pair.flatMap((index) => [load(index), load(index + 1)]));
    Promise.all(request.body.pair.flatMap((index) => { return [index]; }).map(load));
    Promise.all(request.body.pair.flatMap((index) => request.body.groups[index]));
    Promise.all(request.body.pair.flatMap((index) => [...request.body.groups[index]]));
    Promise.all(request.body.pair.flatMap((index) => [request.body.groups[index]]).flatMap((group) => group));
    Promise.all(request.body.labels.flatMap((index) => [load(index)]));
    Promise.all(request.body.pair.flatMap((index) => [1, 2, 3, 4, 5, 6, 7, 8, index]).map(load));
    Promise.all(request.body.pair.flatMap((index) => [request.body.groups[index]])[0].map(load));
    Promise.all(Array.from(request.body.pair).flatMap(() => []));
    Promise.all(Array.from(request.body.pair).flatMap((index) => request.body.groups[index]));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7, 8, 9, 10, 11, 12, 14],
  );
});

test('unbounded-promise-all keeps a tuple bound when flatMap callbacks cannot return arrays', () => {
  const source = `export function collect(
    request: { body: { pair: readonly [number, number]; groups: readonly [number[], number[]]; labels: number[] } },
    load: (value: number) => Promise<number>,
    maybe: (value: number) => number | Promise<number> | undefined,
    mixed: (value: number) => Promise<number> | number[],
    opaque: (value: number) => unknown,
    loose: (value: number) => any,
    boxed: (value: number) => object,
    thenable: (value: number) => PromiseLike<number>,
  ) {
    Promise.all(Array.from(request.body.pair).flatMap((value) => load(value)));
    Promise.all(request.body.pair.flatMap(load));
    Promise.all(request.body.pair.flatMap(async (value) => [value]));
    Promise.all(request.body.pair.flatMap((value) => value + 1).map(load));
    Promise.all(request.body.pair.flatMap(maybe));
    Promise.all(request.body.pair.flatMap(mixed));
    Promise.all(request.body.pair.flatMap(opaque));
    Promise.all(request.body.pair.flatMap(loose));
    Promise.all(request.body.pair.flatMap(boxed));
    Promise.all(request.body.pair.flatMap(thenable));
    Promise.all(request.body.groups.flatMap((group) => group));
    Promise.all(request.body.labels.flatMap(load));
    Promise.all(request.body.groups.flatMap(async (group) => group).flatMap((pending) => pending));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [16, 17, 18, 19, 20, 21, 22],
  );
});

test('unbounded-promise-all trusts a tuple declaration selected by a type guard', () => {
  const source = `type Mixed = { values: readonly [number, number] } | { values: number[] };
  declare function isPair(mixed: Mixed): mixed is { values: readonly [number, number] };
  export function collect(request: { body: { mixed: Mixed } }, lookup: (value: number) => Promise<string>) {
    if (isPair(request.body.mixed)) Promise.all(request.body.mixed.values.map(lookup));
    Promise.all(request.body.mixed.values.map(lookup));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [5],
  );
});

test('unbounded-promise-all follows object enumeration and effective array-like lengths only', () => {
  const source = `export function collect(
    request: { body: Record<string, number> },
    load: (value: number | string) => Promise<number>,
  ) {
    const { count } = request.body;
    const { body } = request;
    Promise.all(Array.from({ length: count }, (_, index) => load(index)));
    Promise.all(Object.keys(body).map(load));
    Promise.all(Object.values(body).map(load));
    Promise.all(Object.entries(body).map(([, value]) => load(value)));
    Promise.all(Array.from({ length: 1, value: count }, (_, index) => load(index + count)));
    Promise.all(Array.from({ ...{ length: count }, length: 1 }, (_, index) => load(index)));
    Promise.all(Array.from({ length: count, [Symbol.iterator]: function* () { yield 1; } }, load));
    Promise.all(Object.values({ fixed: count }).map(load));
    const scoped = (Object: { values(input: Record<string, number>): number[] }) =>
      Promise.all(Object.values(body).map(load));
    return scoped;
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7, 8, 9, 10],
  );
});

test('unbounded-promise-all follows typed parsed request batches without following element-producing transforms', () => {
  const source = `export async function collect(
    request: { json(): Promise<{ batches: string[][] }> },
    loadLabel: (label: string) => Promise<string>,
  ) {
    const { batches } = await request.json();
    const selected = batches.find((batch) => batch.length > 0);
    if (selected) await Promise.all(selected.map(loadLabel));
    const fixed = batches.map(() => ['one']).find((batch) => batch.length > 0);
    if (fixed) await Promise.all(fixed.map(loadLabel));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [7],
  );
});

test('unbounded-promise-all distinguishes standard Array.find from a database collection source', () => {
  const source = `export async function collect(
    table: { find(): Promise<string[]> },
    loadLabel: (label: string) => Promise<string>,
    request: { body: { batches: string[][] } },
  ) {
    const group = [['one', 'two']].find((batch) => batch.length === 2);
    if (group) await Promise.all(group.map(loadLabel));
    const stored = await table.find();
    await Promise.all(stored.map(loadLabel));
    const batches = request.body.batches;
    const batch = batches.find((candidate) => candidate.length > 0);
    if (batch) await Promise.all(batch.map(loadLabel));
    const fixedBatches = batches.map(() => ['one', 'two']);
    const fixedBatch = fixedBatches.find((candidate) => candidate.length > 0);
    if (fixedBatch) await Promise.all(fixedBatch.map(loadLabel));
  }`;
  const findings = lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [9, 12],
  );
});

test('a limiter only bounds work scheduled by its binding; allSettled checks newly started work', () => {
  const findings = (method: string, input: string) =>
    lint(
      "import createLimit from 'p-limit'; const schedule = createLimit(4);" +
        'export function batch(request: { body: { ids: string[], pending: Promise<string>[] } }, work: (id: string) => Promise<string>) {' +
        '\nfunction reuse(p: Promise<string>) { return p; }\nreturn Promise.' +
        method +
        '(' +
        input +
        '); }',
    ).filter((finding) => finding.ruleId === 'unbounded-promise-all');
  for (const method of ['all', 'allSettled']) {
    assert.deepEqual(
      findings(method, 'request.body.ids.map(id => work(id))').map((item) => [item.line, item.column]),
      [[3, 8]],
    );
    assert.equal(
      findings(method, 'request.body.ids.map(id => { const key = id; return schedule(() => work(key)); })').length,
      0,
    );
    assert.equal(findings(method, 'request.body.ids.map(id => schedule(() => work(id)))').length, 0);
  }
  assert.equal(findings('allSettled', 'request.body.pending.map(promise => reuse(promise))').length, 0);
  assert.equal(findings('allSettled', 'request.body.pending').length, 0);
});

test('a proven semaphore narrows an active warning to eager promise allocation', () => {
  const source = `import { Sema as Gate } from 'async-sema';
const concurrency = 5;
export async function upload(request: { body: { items: string[] } }, work: (item: string) => Promise<void>) {
  const { items } = request.body;
  const semaphore = new Gate(concurrency, { capacity: items.length });
  const uploads = items.map(async (item) => {
    try {
      await semaphore.acquire();
      await work(item);
    } finally {
      semaphore.release();
    }
  });
  return await Promise.all(uploads);
}`;
  const findings = (input: string) => lint(input).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
  const bounded = findings(source);
  assert.equal(bounded.length, 1);
  assert.match(bounded[0].message, /semaphore limits concurrent work.*one promise per item/i);
  assert.equal(bounded[0].contextualReason, undefined);

  for (const unsafe of [
    source.replace("'async-sema'", "'./custom-semaphore'"),
    source.replace('await semaphore.acquire();', 'semaphore.acquire();'),
    source.replace(
      'await semaphore.acquire();\n      await work(item);',
      'await work(item);\n      await semaphore.acquire();',
    ),
    source.replace('await work(item);', 'semaphore.release();\n      await work(item);'),
    source.replace('await work(item);', 'return work(item);'),
    source.replace('await work(item);', 'void work(item);'),
    source
      .replace('const semaphore = new Gate(concurrency, { capacity: items.length });', '')
      .replace('try {', 'const semaphore = new Gate(concurrency);\n    try {'),
  ]) {
    const warnings = findings(unsafe);
    assert.equal(warnings.length, 1, unsafe);
    assert.match(warnings[0].message, /without a concurrency limit/, unsafe);
  }
});

test('a synchronous rethrow keeps the shared semaphore allocation warning precise', () => {
  const source = `import { Sema as Gate } from 'async-sema';
declare const log: { error(message: string, error: unknown): void };
declare function retry(): void;
declare function retryTag(parts: TemplateStringsArray, item: string): Promise<void>;
const release = Gate.prototype.release;
function releaseTwice(this: InstanceType<typeof Gate>) { release.call(this); release.call(this); }
const concurrency = 5;
export async function upload(request: { body: { items: string[] } }, work: (item: string) => Promise<void>) {
  const { items } = request.body;
  const semaphore = new Gate(concurrency, { capacity: items.length });
  const uploads = items.map(async (item) => {
    try {
      await semaphore.acquire();
      await work(item);
    } catch (error) {
      console.error("Upload failed", error);
      throw error;
    } finally {
      semaphore.release();
    }
  });
  return await Promise.all(uploads);
}`;
  const findings = (input: string) => lint(input).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
  const [bounded] = findings(source);
  assert.match(bounded.message, /semaphore limits concurrent work.*one promise per item/i);
  assert.equal(bounded.contextualReason, undefined);

  const diagnostic = 'console.error("Upload failed", error);';
  const customLogger = source.replace(diagnostic, 'log.error("Upload failed", toError(error));');
  const [uncertain] = findings(customLogger);
  assert.match(uncertain.message, /acquires a shared semaphore.*catch.*one promise per item/i);
  assert.equal(uncertain.contextualReason, undefined);
  const [releasedEarly] = findings(customLogger.replace('await work(item);', 'semaphore.release(); await work(item);'));
  assert.match(releasedEarly.message, /unbounded collection without a concurrency limit/);

  for (const replacement of [
    'await work(item);',
    'void work(item);',
    'semaphore.release();',
    'undeclaredRecovery(error);',
    'log.error("Upload failed", error);',
    'queueMicrotask(retry);',
    'retryTag`Failed: ${item}`;',
    'Gate.prototype.release = releaseTwice;',
    'console.error("Upload failed", (Gate.prototype.release = releaseTwice, error));',
  ]) {
    const [warning] = findings(source.replace(diagnostic, replacement));
    assert.match(warning.message, /without a concurrency limit/, replacement);
  }
});

test('a limiter also bounds a mapped promise list held in a single-use const', () => {
  const source = `import pLimit from 'p-limit';
export async function count(
  request: { body: { tasks: readonly string[] } },
  getCount: (task: string) => Promise<number>,
) {
  const { tasks } = request.body;
  const limit = pLimit(3);
  const calls = tasks.map((task) => limit(getCount, task));
  return await Promise.all(calls);
}`;
  const findings = (input: string) => lint(input).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
  assert.deepEqual(findings(source), []);
  assert.deepEqual(findings(source.replace('3', 'configuredConcurrency')), []);
  const lateSharedLimit = source.replace('const limit = pLimit(3);', '') + '\nconst limit = pLimit(4);';
  assert.deepEqual(findings(lateSharedLimit), []);
  for (const [module, method, option] of [
    ['p-queue', 'add', 'concurrency'],
    ['bottleneck', 'schedule', 'maxConcurrent'],
  ]) {
    const queued = source
      .replace("import pLimit from 'p-limit'", `import Queue from '${module}'`)
      .replace('pLimit(3)', `new Queue({ ${option}: 3 })`)
      .replace('limit(getCount, task)', `limit.${method}(() => getCount(task))`);
    assert.deepEqual(findings(queued), []);
    assert.equal(findings(queued.replace(`{ ${option}: 3 }`, '')).length, 1);
    assert.equal(findings(queued.replace(`{ ${option}: 3 }`, '{ otherOption: true }')).length, 1);
    assert.equal(findings(queued.replace(`{ ${option}: 3 }`, `{ ${option}: Infinity }`)).length, 1);
    assert.equal(findings(queued.replace(`{ ${option}: 3 }`, `{ ${option}: void 0 }`)).length, 1);
    assert.equal(findings(queued.replace(`{ ${option}: 3 }`, `{ get ${option}() { return Infinity; } }`)).length, 1);
    assert.deepEqual(findings(queued.replace(`{ ${option}: 3 }`, `{ get ${option}() { return 3; } }`)), []);
    const usingOptions = (declaration: string) =>
      queued
        .replace('const limit =', declaration + ' const limit =')
        .replace(`new Queue({ ${option}: 3 })`, 'new Queue(options)');
    assert.deepEqual(findings(usingOptions(`const options = { ${option}: 3 };`)), []);
    assert.equal(findings(usingOptions('const options = {};')).length, 1);
    assert.deepEqual(findings(usingOptions(`const options = {}; options.${option} = 3;`)), []);
    assert.equal(findings(usingOptions(`const ${option} = Infinity; const options = { ${option} };`)).length, 1);
  }
  for (const unrelated of [
    source.replace("'p-limit'", "'./custom-limiter'"),
    source.replace('pLimit(3)', 'pLimit(Infinity)'),
    source.replace('limit(getCount, task)', 'getCount(task)'),
    source
      .replace('const limit = pLimit(3);', '')
      .replace('limit(getCount, task)', '{ const limit = pLimit(3); return limit(getCount, task); }'),
    source.replace('limit(getCount, task)', 'limit(() => 0, getCount(task))'),
    source.replace('return await', 'calls.push(getCount("extra")); return await'),
    source.replace('const calls', 'let calls').replace('return await', 'calls = tasks.map(getCount); return await'),
    source.replace('return await', 'console.log(calls); return await'),
  ]) {
    assert.equal(findings(unrelated).length, 1, unrelated);
  }
});

test('unbounded-promise-all applies the same bound inline and through a single-use const', () => {
  const findings = (body: string) =>
    lint(`export async function saveAll(
  request: { body: { users: string[] } },
  save: (user: string) => Promise<void>,
) {
  ${body}
}`).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
  for (const { users, expected } of [
    { users: "['ada', 'grace']", expected: 0 },
    { users: 'request.body.users', expected: 1 },
  ]) {
    assert.equal(findings(`await Promise.all(${users}.map(save));`).length, expected, users);
    assert.equal(findings(`const jobs = ${users}.map(save);\n  await Promise.all(jobs);`).length, expected, users);
  }
});

test('unbounded-promise-all keeps a single-use const quiet only when its transforms start from a small collection', () => {
  const findings = (body: string) =>
    lint(`declare function getWebhooks(trigger: string): Promise<{ secret: string }[]>;
declare function sendPayload(secret: string): Promise<void>;
declare function getSingleRequest(id: string): Promise<unknown>;
export async function trigger(request: { body: { pair: readonly [string, string] } }) {
  ${body}
}`).filter(({ ruleId }) => ruleId === 'unbounded-promise-all');
  const reported = [
    `const webhooks = await getWebhooks('RECORDING_READY');
  const promises = webhooks.map((webhook) => sendPayload(webhook.secret).catch(() => undefined));
  await Promise.all(promises);`,
    `const results: Record<string, { id: string }> = {};
  const requestFetchingPromises = Object.values(results).map((req) => getSingleRequest(req.id));
  await Promise.all(requestFetchingPromises);`,
  ];
  for (const body of reported) assert.equal(findings(body).length, 1, body);
  const bounded = [
    `const jobs = ['a', 'b'].filter(Boolean).map(sendPayload);\n  await Promise.all(jobs);`,
    `const secrets = ['a', 'b'];\n  const jobs = secrets.map(sendPayload);\n  await Promise.all(jobs);`,
    `const jobs = request.body.pair.map(sendPayload);\n  await Promise.all(jobs);`,
  ];
  for (const body of bounded) assert.deepEqual(findings(body), [], body);
});

const promiseAllFindings = (source: string) =>
  lint(source).filter((finding) => finding.ruleId === 'unbounded-promise-all');

test('unbounded-promise-all accepts runners started up to a concurrency cap', () => {
  const source = `export async function mapLimit(list: string[], concurrency: number, run: () => Promise<void>) {
    const runners: Promise<void>[] = [];
    for (let i = 0; i < Math.min(concurrency, list.length); i++) {
      runners.push(run());
    }
    await Promise.all(runners);
  }`;
  assert.equal(promiseAllFindings(source).length, 0);
});

test('unbounded-promise-all still reports promises pushed once per input item', () => {
  const source = `export async function mapAll(list: string[], other: string[], run: (item: string) => Promise<void>) {
    const byLength: Promise<void>[] = [];
    for (let i = 0; i < Math.min(other.length, list.length); i++) {
      byLength.push(run(list[i]));
    }
    const byItem: Promise<void>[] = [];
    for (const item of list) {
      byItem.push(run(item));
    }
    await Promise.all(byLength);
    await Promise.all(byItem);
  }`;
  assert.equal(promiseAllFindings(source).length, 2);
});

test('unbounded-promise-all accepts one promise per entry of a short private list', () => {
  const source = `const transports = [{ send: (id: string) => Promise.resolve(id) }, { send: (id: string) => Promise.resolve(id) }];
  export async function publish(id: string) {
    const pending: Promise<string>[] = [];
    for (const transport of transports) {
      pending.push(transport.send(id));
    }
    return Promise.all(pending);
  }`;
  assert.equal(promiseAllFindings(source).length, 0);
});

test('unbounded-promise-all reports loops over a list that can grow', () => {
  const source = `const transports = [{ send: (id: string) => Promise.resolve(id) }];
  export function register(transport: { send: (id: string) => Promise<string> }) {
    transports.push(transport);
  }
  export async function publish(id: string) {
    const pending: Promise<string>[] = [];
    for (const transport of transports) {
      pending.push(transport.send(id));
    }
    return Promise.all(pending);
  }`;
  assert.equal(promiseAllFindings(source).length, 1);
});

test('unbounded-promise-all accepts a filtered short literal that is only measured', () => {
  const source = `export async function shutdown(first?: () => Promise<void>, second?: () => Promise<void>) {
    const pending = [first?.(), second?.()].filter((promise) => promise !== undefined);
    if (pending.length === 0) return;
    await Promise.all(pending);
  }`;
  assert.equal(promiseAllFindings(source).length, 0);
});

test('unbounded-promise-all reports a filtered list that is also handed elsewhere', () => {
  const source = `export async function shutdown(items: Array<() => Promise<void>>, track: (list: Promise<void>[]) => void) {
    const pending = items.map((item) => item()).filter(Boolean);
    track(pending);
    await Promise.all(pending);
  }`;
  assert.equal(promiseAllFindings(source).length, 1);
});

test('unbounded-promise-all does not treat a const alias of another collection size as a cap', () => {
  const source = `export async function mapAll(list: string[], other: string[], run: (item: string) => Promise<void>) {
    const count = other.length;
    const { length: otherSize } = other;
    const byAlias: Promise<void>[] = [];
    for (let i = 0; i < Math.min(count, list.length); i++) {
      byAlias.push(run(list[i]));
    }
    const byDestructured: Promise<void>[] = [];
    for (let i = 0; i < Math.min(otherSize, list.length); i++) {
      byDestructured.push(run(list[i]));
    }
    await Promise.all(byAlias);
    await Promise.all(byDestructured);
  }`;
  assert.equal(promiseAllFindings(source).length, 2);
});

test('unbounded-promise-all analyses a batch declared and awaited inside a short literal loop', () => {
  const source = `export {};
const items = ['a', 'b'];

for (const id of items) {
  const jobs: Promise<void>[] = [];
  jobs.push(Promise.resolve());
  await Promise.all(jobs);
  await Promise.all(jobs);
}`;
  assert.doesNotThrow(() => promiseAllFindings(source));
});

test('unbounded-promise-all does not treat a request-controlled operand as a concurrency cap', () => {
  const source = `export async function mapAll(req: { query: { limit: number } }, list: string[], run: (item: string) => Promise<void>) {
    const runners: Promise<void>[] = [];
    for (let i = 0; i < Math.min(req.query.limit, list.length); i++) {
      runners.push(run(list[i]));
    }
    await Promise.all(runners);
  }`;
  assert.equal(promiseAllFindings(source).length, 1);
});
