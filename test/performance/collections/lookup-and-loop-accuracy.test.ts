import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

const environment = { 'process.d.ts': 'declare const process: { env: Record<string, string | undefined> };' };

function membership(source: string) {
  const findings = lint(source, environment).filter(({ ruleId }) => ruleId === 'array-repeated-membership');
  assert.equal(findings.length, 1);
  return findings[0].contextualReason;
}

test('membership over lists from static environment keys retains configuration-specific advice', () => {
  const source = `
    function readList(): string {
      const first = process.env.primary;
      if (first !== undefined && first.length > 0) return first;
      const second = process.env['SECONDARY'];
      if (second) return second;
      return '';
    }
    export function absent(rows: string[]) {
      const text = readList();
      const list = text.split(',').map(row => row.trim()).filter(row => row.length);
      const missing = rows.filter(row => !list.includes(row));
      return text + missing.join(',');
    }`;
  assert.match(membership(source) ?? '', /environment configuration/);
  assert.match(membership(source.replaceAll('process', 'pr\\u006fcess')) ?? '', /environment configuration/);
  for (const operator of ['??', '||']) {
    const fallback = source.replace("return '';", `return process.env.NAMES ${operator} '';`);
    assert.match(membership(fallback) ?? '', /environment configuration/);
    assert.equal(membership(fallback.replace(`${operator} ''`, `${operator} 'other'`)), undefined);
  }
  assert.match(
    membership(source.replace('readList();', 'process.env.NAMES ?? "";')) ?? '',
    /environment configuration/,
  );
  for (const other of [
    source
      .replace('return second;', 'return getRows();')
      .replace('function readList', 'declare function getRows(): string; function readList'),
    source.replace('return second;', 'return "a,b,c";'),
    source.replace('const missing', 'list.push(...rows); const missing'),
    source.replace('const missing', 'const alias = list; alias.push(...rows); const missing'),
    source.replace('const missing', 'inspect(list); const missing'),
    source.replace('const text', 'readList = () => rows.join(","); const text'),
    source.replace('map(row => row.trim())', 'flatMap(row => rows)'),
    source.replace('function readList', 'const process = {env:{primary:"a",SECONDARY:"b"}}; function readList'),
  ])
    assert.equal(membership(other), undefined, other);
});

test('static configuration passed to a private list parser retains advice unless it can change', () => {
  const source = `
    interface AppConfigService { get(key: string): string }
    type Settings = { names: string };
    const matches = (previous: Settings, current: Settings) => previous.names === current.names;
    const collect = ({names}: Settings) => {
      const explicit = names.split(',').map(name => name.trim());
      const found = [];
      for (const candidate of ['fallback', ...explicit]) {
        if (explicit.includes(candidate)) found.push(candidate);
      }
      return found;
    };
    export function resolve(service: Pick<AppConfigService, 'get'>, previous: Settings, key: string) {
      const settings = { names: service.get('ALLOWED_NAMES') };
      if (matches(previous, settings)) return [];
      return collect(settings);
    }
  `;
  assert.match(membership(source) ?? '', /configuration service/);
  for (const other of [
    source.replaceAll('AppConfigService', 'DataService'),
    source.replace("'ALLOWED_NAMES'", 'key'),
    source.replace('const collect', 'export const collect'),
    source.replace('return collect', 'collect(previous); return collect'),
    source.replace('return collect', 'settings.names = key; return collect'),
    source.replace(
      'return collect(settings);',
      'update(); return collect(settings); function update() { settings.names = key; }',
    ),
    source.replace('previous.names === current.names', '(current.names = previous.names)'),
    source.replace('const found', "explicit.push('other'); const found"),
  ]) {
    assert.equal(membership(other), undefined, other);
  }
});

test('request, database and mixed input lists stay at default even alongside configuration', () => {
  const source = (text: string) => `
    export async function pick(rows: string[], request: { body: string }, db: { read(): Promise<string> }) {
      const fallback = process.env.NAMES ?? '';
      const ids = (${text}).split(',');
      return rows.filter(row => ids.includes(row));
    }`;
  for (const text of [
    'request.body',
    'await db.read()',
    'process.env.NAMES || request.body',
    'fallback + request.body',
  ]) {
    assert.equal(membership(source(text)), undefined, text);
  }
});

test('returning from a mapping callback does not stop repeated accumulator copies', () => {
  const source = [
    'export function build(rows: number[]) {',
    '  let a: number[] = [], b: number[] = [], c: number[] = [], d: number[] = [], e: number[] = [];',
    '  rows.forEach(row => { a = [...a, row]; return; });',
    '  rows["map"](row => { if (row) { b = [...b, row]; } return row; });',
    '  rows.some(row => { c = [...c, row]; return true; });',
    '  for (const row of rows) { d = [...d, row]; break; }',
    '  for (const row of rows) { if (row) { e = [...e, row]; return e; } }',
    '  return [a,b,c,d,e];',
    '}',
  ].join('\n');
  assert.deepEqual(
    lint(source)
      .filter(({ ruleId }) => ruleId === 'loop-copy-accumulator')
      .map(({ line }) => line),
    [3, 4],
  );
});

test('a one-statement bounded copy has the same advice with and without braces', () => {
  const findings = lint(`
    export function build(rows: number[]) {
      let a: number[] = [];
      for (const row of [1, 2]) a = [...a, row];
      let b: number[] = [];
      for (const row of [1, 2]) { b = [...b, row]; }
      let c: number[] = [];
      for (const row of rows) c = [...c, row];
      return [a,b,c];
    }`).filter(({ ruleId }) => ruleId === 'loop-copy-accumulator');
  assert.deepEqual(
    findings.map(({ contextualReason }) => Boolean(contextualReason)),
    [true, true, false],
  );
});

test('only a prepended ancestor path needs reversal after collecting the labels', () => {
  function pathCopy(items: string) {
    const source = `
      interface Row { id: number; parentId: number; name: string }
      export function path(rows: Row[], id: number) {
        let labels: string[] = [];
        while (id) {
          const row = rows.find(candidate => candidate.id === id);
          if (!row) break;
          labels = [${items}];
          id = row.parentId;
        }
        return labels;
      }
    `;
    const findings = lint(source).filter(({ ruleId }) => ruleId === 'loop-copy-accumulator');
    assert.equal(findings.length, 1);
    return findings[0];
  }
  const prepended = pathCopy('row.name, ...labels');
  assert.match(prepended.message, /reverse it once/);
  assert.match(prepended.contextualReason ?? '', /depth of one path/);
  const appended = pathCopy('...labels, row.name');
  assert.match(appended.message, /Append in place/);
  assert.equal(appended.contextualReason, undefined);
});

test('ancestor paths are contextual and preserve prepend order in advice', () => {
  const source = `export function path(nodes: {id:string, parentId:string | null, name:string}[], current: string | null) {
    let names: string[] = [];
    while (current) {
      const node = nodes.find(item => item.id === current);
      if (!node) break;
      names = [node.name, ...names];
      current = node.parentId;
    }
    return names;
  }`;
  const copy = (code: string) => {
    const finding = lint(code).find(({ ruleId }) => ruleId === 'loop-copy-accumulator');
    assert.ok(finding);
    return finding;
  };
  assert.match(copy(source).contextualReason ?? '', /parent links/);
  assert.match(copy(source).message, /reverse/);
  assert.equal(copy(source.replaceAll('parentId', 'nextId')).contextualReason, undefined);
  assert.equal(copy(source.replace('item.id === current', 'item.id === "fixed"')).contextualReason, undefined);
});

test('a loop that awaits a network request per iteration is contextual, a loop without one is not', () => {
  const pages = (awaited: string) => `
    declare function load(url: string): Promise<{ names: string[]; next: string | null }>;
    export async function collect(first: string) {
      let all: string[] = [];
      let next: string | null = first;
      while (next) {
        const page = ${awaited};
        all = all.concat(page.names);
        next = page.next;
      }
      return all;
    }`;
  const finding = (code: string) => {
    const [copy] = lint(code).filter(({ ruleId }) => ruleId === 'loop-copy-accumulator');
    assert.ok(copy);
    return copy;
  };
  assert.match(
    finding(pages('await (await fetch(next!)).json() as { names: string[]; next: string | null }')).contextualReason ??
      '',
    /network request/,
  );
  assert.equal(finding(pages('await load(next!)')).contextualReason, undefined);
});
