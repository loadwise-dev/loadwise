import assert from 'node:assert/strict';
import path from 'node:path';
import { test } from 'node:test';
import { lint, withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import type { ProgramAdapter } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';
import { reasonOf } from '../../types/finding-reason.js';
import { sourceFileOf } from '../../types/program-files.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { tempProject } from '../../shared/temp-project.js';

function copyingReducers(source: string) {
  return lint(source).filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
}

test('schema selectors distinguish TypeORM conflict paths from ordinary runtime keys', () => {
  const source = `
    import type { FindOptionsWhere } from 'typeorm';
    import type { UpsertOptions } from 'typeorm/repository/UpsertOptions';
    export function targets<T>(rows: T[], options: string[] | UpsertOptions<T>, keys: string[]) {
      const paths = Array.isArray(options) ? options : (options.conflictPaths ?? []);
      const names = Array.isArray(paths) ? paths : Object.keys(paths);
      return rows.map(row => {
        keys.reduce<FindOptionsWhere<T>>((out,key) => ({...out,[key]:row[key]}), {});
        return names.reduce<FindOptionsWhere<T>>((out,key) => ({...out,[key]:row[key]}), {});
      });
    }
  `;
  assert.deepEqual(reducerContexts(source), [
    [8, false],
    [9, true],
  ]);
  assert.deepEqual(reducerContexts(source.replace('typeorm/repository/UpsertOptions', 'other')), [
    [8, false],
    [9, false],
  ]);
  assert.deepEqual(reducerContexts(source.replace('const paths', 'if (keys.length) options = keys; const paths')), [
    [8, false],
    [9, false],
  ]);
});

test('destructured field lists follow non-expanding projections of fixed registry rows only', () => {
  const source = `
    const table = {small:{a:'a'},large:{a:'a',b:'b'}} as const;
    const build = ({ fields }: { fields: {name:string}[] }) =>
      fields.reduce((out,field) => ({...out,[field.name]:true}), {});
    export function run(kind: 'small'|'large', extra:{name:string}[]) {
      const names = Object.values(table[kind]);
      const fields = names.filter(Boolean).flatMap(name => {
        const field = {name};
        return [field];
      });
      if (!fields.length) return;
      return build({fields});
    }
  `;
  const files = {
    'tables.ts': "export const table = {small:{a:'a'},large:{a:'a',b:'b'}} as const;",
    'mutate.ts': "import {table} from './tables'; Object.assign(table.small, runtimeFields);",
  };
  assert.deepEqual(reducerContexts(source, files), [[4, true]]);
  for (const dynamic of [
    source.replace('return [field]', 'return [field,...extra]'),
    source.replace('return build', 'fields.push(...extra); return build'),
    source.replace('return build', 'build({fields: extra}); return build'),
    source.replace('const build', 'export const build'),
    source + 'export { build };',
    source + 'export { build as project };',
    source + 'export { table };',
    source.replace(/const table = .*;/, "import { table } from './tables';"),
  ])
    assert.deepEqual(reducerContexts(dynamic, files), [[4, false]]);
});

test('catalog entries projected by a private helper stay contextual only when all rows have fixed fields', () => {
  const source = `
    import { rules, tags } from './catalog';
    const project = (fields: Record<string,string>) =>
      Object.entries(fields).reduce((out,[key,value]) => ({...out,[key]:value}), {});
    export function render(kind: 'one'|'two', enabled: boolean) {
      const selected = enabled ? rules[kind] : undefined;
      project(selected?.fields ?? {});
      project(tags[kind].fields);
    }
  `;
  const catalog = `
    const types = {one:'one',two:'two'} as const;
    export const rules = {
      [types.one]: {fields:{label:'text'}}, [types.two]: {fields:{}}
    } as const satisfies Record<string,unknown>;
    export const tags = {one:{fields:{}}, two:{fields:{href:'link'}}} as const;
  `;
  const local =
    source.replace("import { rules, tags } from './catalog';", '') + catalog.replaceAll('export const', 'const');
  assert.deepEqual(reducerContexts(local), [[4, true]]);
  assert.deepEqual(
    reducerContexts(source, {
      'catalog.ts': catalog,
      'mutate.ts': "import {tags} from './catalog'; Object.assign(tags.one.fields, runtimeFields);",
    }),
    [[4, false]],
  );
  assert.deepEqual(reducerContexts(local.replace("href:'link'", '...external')), [[4, false]]);
  assert.deepEqual(reducerContexts(local + 'mutate(rules);'), [[4, false]]);
});

test('catalog entries with local overrides reject runtime writes and aliases', () => {
  const source = `
    const project = (fields: Record<string,string>) =>
      Object.entries(fields).reduce((out,[key,value]) => ({...out,[key]:value}), {});
    export function render(kind: 'one'|'two', extra: string) {
      const rules = { one: {label:'text'}, two: {href:'link'} };
      project(rules[kind]);
      project({...rules['one'], text: extra});
    }
  `;
  assert.deepEqual(reducerContexts(source), [[3, true]]);
  const mutating = source
    .replace('=>\n      Object.entries', '=> { const result =\n      Object.entries')
    .replace('), {});', '), {}); Object.assign(fields, extras); return result; }');
  assert.deepEqual(reducerContexts(mutating), [[3, false]]);
  assert.deepEqual(reducerContexts(mutating.replace('project(rules[kind])', 'project({...rules[kind]})')), [[3, true]]);
  for (const mutation of [
    'rules[kind][extra] = extra;',
    'const row = rules[kind]; row[extra] = extra;',
    'mutate(rules);',
  ]) {
    assert.deepEqual(
      reducerContexts(source.replace('project(rules', mutation + ' project(rules')),
      [[3, false]],
      mutation,
    );
  }
});

test('projecting keys of one indexed object can transform fields through local constants', () => {
  const source = `
    export function compare<T extends object, K extends keyof T>(row: T[K], keys: (keyof T[K])[]) {
      keys.reduce((out, key) => {
        const current = row[key];
        if (current) {
          const ordered = String(current);
          return { ...out, [key]: JSON.stringify(ordered) };
        }
        return { ...out, [key]: current };
      }, {});
      keys.reduce((out, key) => {
        let current = row[key];
        return { ...out, [key]: current };
      }, {});
    }
  `;
  assert.deepEqual(reducerContexts(source), [
    [7, false],
    [13, false],
  ]);
  const known = source.replace(
    'T extends object, K extends keyof T',
    'T extends Record<string, {id:string; title:string}>, K extends string',
  );
  assert.deepEqual(reducerContexts(known), [
    [7, true],
    [13, false],
  ]);
});

test('filtered keyof projections allow the source as alternative seed, but reject unrelated or dictionary seeds', () => {
  const source = `
    type Names<T> = Extract<keyof T, string>;
    type TextKeys<T> = { [K in Names<T>]: T[K] extends string ? K : never }[Names<T>];
    export function trim<T, Keys extends TextKeys<T>[]>(obj: T, keys: Keys, pick: boolean, other: T) {
      keys.reduce((out, key) => {
        const value = obj[key];
        if (typeof value !== "string") return out;
        return { ...out, [key]: String(value) };
      }, pick ? ({} as T) : obj);
      keys.reduce((out, key) => ({ ...out, [key]: obj[key] }), pick ? ({} as T) : other);
    }
    export function open<T extends Record<string, string>>(obj: T, keys: TextKeys<T>[]) {
      keys.reduce((out, key) => ({ ...out, [key]: obj[key] }), {});
    }
  `;
  assert.deepEqual(reducerContexts(source), [
    [8, true],
    [10, false],
    [13, false],
  ]);
});

test('enum-style const tables preserve the finite domain limit without widening the arbitrary table limit', () => {
  const fields = (size: number) => Array.from({ length: size }, (_, index) => `k${index}: 'k${index}'`).join(',');
  assert.deepEqual(
    reducerContexts(`
    const names = { ${fields(43)} } as const;
    const open = { ${fields(43)} };
    const mixed = { ${fields(43)}, extra: "value" } as const;
    const large = { ${fields(65)} } as const;
    export function select() {
      Object.keys(names).reduce((out, key) => ({...out, [key]: true}), {});
      Object.keys(open).reduce((out, key) => ({...out, [key]: true}), {});
      Object.keys(mixed).reduce((out, key) => ({...out, [key]: true}), {});
      Object.keys(large).reduce((out, key) => ({...out, [key]: true}), {});
    }
  `),
    [
      [7, true],
      [8, false],
      [9, false],
      [10, false],
    ],
  );
});

test('precomputed field lists stay bounded only when each registry row is literal and projections cannot expand it', () => {
  const source = `
    import { mapped, listed, dynamic, expanded, mutable } from './registry';
    export function project(kind: 'record', additional: string[]) {
      const keys: readonly string[] = mapped[kind];
      keys.reduce((out,key) => ({...out,[key]: true}), {});
      listed[kind].reduce((out,key) => ({...out,[key]: true}), {});
      dynamic[kind].reduce((out,key) => ({...out,[key]: true}), {});
      expanded[kind].reduce((out,key) => ({...out,[key]: true}), {});
      mutable[kind].push(...additional);
      mutable[kind].reduce((out,key) => ({...out,[key]: true}), {});
    }
  `;
  const registry = `
    declare const extra: Record<string, boolean>;
    declare const values: string[];
    const kinds = { record: 'record' } as const;
    const definitions = {record: {field: true}} as const;
    const userDefinitions = {record: {...extra}} as const;
    const fields = (kind: 'record') => {
      const row = definitions[kind];
      return Object.entries(row).filter(([,enabled]) => enabled).map(([name]) => name);
    };
    const choose = (kind: 'record') => {
      const row = definitions[kind];
      return Object.entries(row).flatMap(([name,enabled]) => enabled ? [name] : []);
    };
    const unrestricted = (kind: 'record') => {
      const row = userDefinitions[kind];
      return Object.entries(row).filter(([,enabled]) => enabled).map(([name]) => name);
    };
    const expand = (kind: 'record') => {
      const row = definitions[kind];
      return Object.entries(row).flatMap(([,enabled]) => enabled ? [...values] : []);
    };
    export const mapped = Object.values(kinds).reduce((all,kind) => ({...all, [kind]: fields(kind)}), {} as Record<'record', string[]>);
    export const listed = {record: choose('record')};
    export const dynamic = {record: unrestricted('record')};
    export const expanded = {record: expand('record')};
    export const mutable = {record: choose('record')};
  `;
  assert.deepEqual(reducerContexts(source, { 'registry.ts': registry }), [
    [5, true],
    [6, true],
    [7, false],
    [8, false],
    [10, false],
  ]);
});

test('generic field projections are contextual while dictionaries and unrelated keys stay actionable', () => {
  const reports = copyingReducers(`
    export function pick<T extends object, Keys extends (keyof T)[]>(source: T, keys: Keys, names: string[]) {
      keys.reduce((out, key) => ({ ...out, [key]: source[key] }), {});
      keys.reduce((out, key) => {
        const value = String(source[key]);
        return { ...out, [key]: value };
      }, {});
      keys.reduce((out, key, i) => ({ ...out, [i]: source[key] }), {});
      keys.reduce((out, key) => ({ ...out, [key]: true }), {});
      keys.reduce((out, key) => [...out, source[key]], [] as unknown[]);
      names.reduce((out, key) => ({ ...out, [key]: source[key as keyof T] }), {});
    }
    export function dictionary<T extends Record<string, unknown>>(source: T, keys: (keyof T)[]) {
      keys.reduce((out, key) => ({ ...out, [key]: source[key] }), {});
    }
  `);
  assert.deepEqual(
    reports.map(({ line }) => line),
    [3, 6, 8, 9, 10, 11, 14],
  );
  assert.deepEqual(
    reports.filter(({ contextualReason }) => contextualReason).map(({ line }) => line),
    [3, 6],
  );
});

test('a fixed index can copy only once, while other branches and reused indices still grow', () => {
  const source = [
    'export function build(items: number[]) {',
    '  items.reduce<number[]>((out, item, i) => i === 0 ? [...out, item] : out, []);',
    '  items.reduce<number[]>((out, item, i) => 1 !== i ? out : [...out, item], []);',
    '  items.reduce<number[]>((out, item, i) => { if (i === 2) return [...out, item]; return out; }, []);',
    '  items.reduce<number[]>((out, item, i) => i !== 0 ? [...out, item] : out, []);',
    '  items.reduce<number[]>((out, item, i) => { i = 0; return i === 0 ? [...out, item] : out; }, []);',
    '  items.reduce<number[]>((out, item, i) => item === 0 ? [...out, item] : out, []);',
    '  items.reduce<number[]>((out, item, i) => {',
    '    if (i === 0) return [...out, item];',
    '    return out.concat(item);',
    '  }, []);',
    '  items.reduce<number[]>((out, item, i) => { { const i = 0; if (i === 0) return [...out, item]; } return out; }, []);',
    '}',
  ].join('\n');
  assert.deepEqual(
    copyingReducers(source).map(({ line }) => line),
    [5, 6, 7, 10, 12],
  );
});

test('only a terminating index guard limits later reducer copies to a single step', () => {
  for (const method of ['reduce', 'reduceRight']) {
    const source = `export function build(items: number[]) {
      items.${method}<number[]>((out, item, i) => { if (i !== 0) return out; return [...out, item]; }, []);
      items.${method}<number[]>((out, item, i) => { if (1 !== i) { return out; } return [...out, item]; }, []);
      items.${method}<number[]>((out, item, i) => { if (i !== 0) item += 1; return [...out, item]; }, []);
      items.${method}<number[]>((out, item, i) => { if (i !== 0) return [...out, item]; return out; }, []);
      items.${method}<number[]>((out, item, i) => { i = 0; if (i !== 0) return out; return [...out, item]; }, []);
      items.${method}<number[]>((out, item, i) => { if (i !== 0) { if (item) return out; else throw Error(); } return [...out, item]; }, []);
      items.${method}<number[]>((out, item, i) => { if (i !== 0) { if (item) return out; } return [...out, item]; }, []);
    }`;
    assert.deepEqual(
      copyingReducers(source).map(({ line }) => line),
      [4, 5, 6, 8],
      method,
    );
  }
});

test('reduceRight checks standard arrays and retains the one-step and non-growing controls', () => {
  const source = [
    'export function build(items: number[], custom: { reduceRight: Array<number>["reduceRight"] }) {',
    '  items.reduceRight<number[]>((out, item) => [item, ...out], []);',
    '  items.reduceRight<Record<number, number>>((out, item) => ({ ...out, [item]: item }), {});',
    '  items.reduceRight<number[]>((out, item) => { out.push(item); return out; }, []);',
    '  [1].reduceRight<number[]>((out, item) => [...out, item], []);',
    '  items.reduceRight<number[]>((out, item, i) => i === 0 ? [...out, item] : out, []);',
    '  custom.reduceRight<number[]>((out, item) => [...out, item], []);',
    '}',
  ].join('\n');
  assert.deepEqual(
    copyingReducers(source).map(({ line }) => line),
    [2, 3],
  );
});

test('finite value types do not bound repeated appends or keys derived from the index', () => {
  const source = [
    "type EventKind = 'read' | 'write';",
    'export function replay(events: EventKind[], defaults: Record<EventKind, string[]>) {',
    '  events.reduce<string[]>((out, event) => [...out, event], []);',
    '  events.reduce<string[]>((out, event) => out.concat(event), []);',
    '  events.reduce<Record<number, string>>((out, event, i) => ({ ...out, [i]: event }), {});',
    '  events.reduce<string[]>((out, event) => [...out, ...defaults[event]], []);',
    '  events.reduce<Record<string, boolean>>((out, event) => ({ ...out, [event]: true }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [3, false],
    [4, false],
    [5, false],
    [6, true],
  ]);
});

test('a literal membership test bounds distinct keys even when input values repeat', () => {
  const source = [
    'export function collect(keys: string[]) {',
    "  keys.filter(key => ['red', 'green'].includes(key)).reduce((out, key) => ({ ...out, [key]: true }), {});",
    "  keys.reduceRight((out, key) => ['red', 'green'].includes(key) ? { ...out, [key]: true } : out, {});",
    '  keys.reduce((out, key, index) => ({ ...out, [index % 4]: key }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [2, true],
    [3, true],
    [4, true],
  ]);
});

test('an assignment before the spread can grow a reducer with otherwise bounded keys', () => {
  const source = [
    'export function collect(keys: string[]) {',
    '  keys.reduce<Record<string, boolean>>((out, key, index) => ({ [index % 4]: (out[key] = true), ...out }), {});',
    "  keys.filter(key => ['red'].includes(key)).reduce<Record<string, boolean>>((out, key, index) => ({ [key]: (out[index] = true), ...out }), {});",
    "  keys.reduce<Record<string, boolean>>((out, key, index) => ['red'].includes(key) ? { [key]: (out[index] = true), ...out } : out, {});",
    '}',
  ];
  const reports = copyingReducers(source.join('\n'));
  assert.deepEqual(
    reports.map(({ line, column, contextualReason }) => [line, column, contextualReason]),
    [2, 3, 4].map((line) => [line, source[line - 1].indexOf('...out') + 1, undefined]),
  );
});

test('a filtered key list is bounded only when the membership table stays unchanged', () => {
  const source = [
    'export function project(fields: Record<string, string>, more: string[]) {',
    "  const fixed = ['first', 'second'];",
    "  const growing = ['first'];",
    '  growing.push(...more);',
    "  const escaped = ['first'];",
    '  const alias = escaped;',
    '  alias.push(...more);',
    ...['fixed', 'growing', 'escaped'].map(
      (list) =>
        `  Object.keys(fields).filter(key => ${list}.includes(key)).reduce((out, key) => { return { ...out, [key]: fields[key] }; }, {});`,
    ),
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [8, true],
    [9, false],
    [10, false],
  ]);
});

test('filtering keys from a constant table preserves its bound across immutable local bindings', () => {
  const source = [
    "const fixed = { first: ['one'], second: ['two'] };",
    'export function collect(selected: string[], dynamic: Record<string, string[]>) {',
    '  const names = Object.keys(fixed);',
    '  const keep = names.filter(name => selected.includes(name));',
    '  keep.reduce<string[]>((out, key) => [...out, ...fixed[key]], []);',
    '  const others = Object.keys(dynamic).filter(name => selected.includes(name));',
    '  others.reduce<string[]>((out, key) => [...out, ...dynamic[key]], []);',
    '  const mutable = Object.keys(fixed).filter(name => selected.includes(name));',
    '  mutable.push(...selected);',
    '  mutable.reduce<string[]>((out, key) => [...out, ...fixed[key]], []);',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [5, true],
    [7, false],
    [10, false],
  ]);
});

test('a value check does not bound other keys, appended items, or unguarded writes', () => {
  const source = [
    'export function collect(keys: string[], allowed: string[], start: Record<string, string>) {',
    "  keys.filter(key => ['red'].includes(key)).reduce((out, key, index) => ({ ...out, [index]: key }), {});",
    "  keys.filter(key => ['red'].includes(key)).reduce<string[]>((out, key) => [...out, key], []);",
    "  keys.reduce((out, key) => ({ ...out, [key]: ['red'].includes(key) ? key : undefined }), {});",
    "  keys.reduce((out, key) => ['red'].includes(key) ? out : { ...out, [key]: true }, {});",
    '  keys.filter(key => allowed.includes(key)).reduce((out, key) => ({ ...out, [key]: true }), {});',
    "  keys.filter(async key => ['red'].includes(key)).reduce((out, key) => ({ ...out, [key]: true }), {});",
    "  keys.filter(key => ['red'].includes(key)).reduce((out, key) => ({ ...out, [key]: key }), start);",
    '  keys.reduce((out, key, index) => ({ ...out, [index % keys.length]: key }), {});',
    '  keys.reduce((out, key, index) => ({ ...out, [index % 4]: key, [key]: true }), {});',
    '  keys.reduce((out, key) => ({ ...out, [Number(key) % 4]: key }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(
    reducerContexts(source),
    Array.from({ length: 10 }, (_, index) => [index + 2, false]),
  );
});

test('a later nested-array copy stays visible even when a simpler UI branch returns first', () => {
  const file = 'components/Groups.tsx';
  const source = [
    'type Entry = { label: string; rows?: string[] };',
    'export function render(entries: Entry[]) {',
    '  return entries.reduce<string[]>((out, entry) => {',
    '    if (!entry.rows) return [...out, entry.label];',
    '    return [...out, ...entry.rows];',
    '  }, []);',
    '}',
  ].join('\n');
  withProgram('export {};', { [file]: source }, (program) => {
    const input = sourceFileOf(program, packagePath('test/performance/virtual-project', file));
    const copies = analyzeFile(program, input).filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
    assert.deepEqual(
      copies.map(({ line, contextualReason }) => [line, contextualReason]),
      [[5, undefined]],
    );
  });
});

test('reducers over a small fixed set of own object properties do not report growing copies', () => {
  const findings = copyingReducers(`
    function options(port: number) {
      Object.entries({ host: 'localhost', port, tls: true, a: 1, b: 2, c: 3, d: 4, e: 5, f: 6 })
        .reduce<Record<string, unknown>>((result, [key, value]) => {
        if (value !== undefined) return { ...result, [key]: value };
        return result;
      }, {});
      Object.keys({ host: 'localhost', port }).reduce<string[]>((list, key) => [...list, key], []);
      Object.values({ host: 'localhost', port }).reduce<unknown[]>((list, value) => [...list, value], []);
    }
  `);
  assert.equal(findings.length, 0);
});

test('reducers still report when the object source or enumeration is not statically bounded', () => {
  const findings = copyingReducers(`
    function options(options: Record<string, number>, key: string) {
      Object.keys(options).reduce<string[]>((list, name) => [...list, name], []);
      Object.keys({ ...options }).reduce<string[]>((list, name) => [...list, name], []);
      Object.keys({ [key]: 1 }).reduce<string[]>((list, name) => [...list, name], []);
      Object.keys({ a: 1, b: 2, c: 3, d: 4, e: 5, f: 6, g: 7, h: 8, i: 9,
        j: 10, k: 11, l: 12, m: 13, n: 14, o: 15, p: 16, q: 17 })
        .reduce<string[]>((list, name) => [...list, name], []);
    }
    function custom(names: string[]) {
      const Object = { keys(_input: object) { return names; } };
      Object.keys({ a: 1 }).reduce<string[]>((list, name) => [...list, name], []);
    }
  `);
  assert.equal(findings.length, 5);
});

test('reducers still report when the same file replaces the built-in enumeration method', () => {
  const findings = copyingReducers(`
    function options(names: string[]) {
      Object.keys = () => names;
      return Object.keys({ a: 1 }).reduce<string[]>((list, name) => [...list, name], []);
    }
  `);
  assert.equal(findings.length, 1);
});

function reducerContexts(source: string, files: FileMap = {}) {
  return lint(source, files)
    .filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator')
    .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]);
}

test('slice windows cap reducer growth using actual index semantics, including negative zero', () => {
  const inputs: [string, boolean][] = [
    ['rows.slice(101, 109)', true],
    ['rows.slice(101, 110)', false],
    ['rows.slice(-8)', true],
    ['rows.slice(-9)', false],
    ['rows.slice(-14, -6)', true],
    ['rows.slice(-14, -5)', false],
    ['rows.slice(-0)', false],
    ['rows.slice(0, -1)', false],
    ['rows.slice(-5, stop).filter(Boolean)', true],
    ['rows.slice(start, 5).map(item => item)', true],
    ['rows.slice(start, stop)', false],
    ['rows.slice(start, -2)', false],
    ['rows.slice(offset, end)', true],
    ['rows.slice(...args)', false],
    ['other.slice(4, 6)', false],
  ];
  const source = [
    'export function pick(rows: string[], start: number, stop: number, args: [number, number]) {',
    '  const offset = 30, end = 33;',
    '  const other = { slice(_a: number, _b: number) { return rows; } };',
    ...inputs.map(([input]) => `  ${input}.reduce<string[]>((out, item) => [...out, item], []);`),
    '}',
  ].join('\n');
  assert.deepEqual(
    reducerContexts(source),
    inputs.map(([, bounded], index) => [index + 4, bounded]),
  );
});

test('slice bounds agree with JavaScript for windows measured from either end', () => {
  const indices = [-20, -9, -8, -1, 0, 1, 8, 9, 20];
  const windows = indices.flatMap((start) => [...indices, undefined].map((end) => ({ start, end })));
  const source = [
    'export function build(rows: string[]) {',
    ...windows.map(
      ({ start, end }) =>
        `  rows.slice(${start}${end === undefined ? '' : ', ' + end}).reduce<string[]>((out, row) => [...out, row], []);`,
    ),
    '}',
  ].join('\n');
  // Beyond twice the maximum absolute index all opposing windows have crossed
  // and every unbounded prefix in this sample has grown beyond eight items.
  const lengths = Array.from({ length: 50 }, (_, size) => Array(size));
  assert.deepEqual(
    reducerContexts(source),
    windows.map(({ start, end }, index) => [index + 2, lengths.every((list) => list.slice(start, end).length <= 8)]),
  );
});

test('a mutable alias or an object spread prevents a small literal from proving a reducer bound', () => {
  const source = [
    'export function build(data: Record<string, string>, rows: string[]) {',
    '  const items: string[] = [];',
    '  const alias = items;',
    '  alias.push(...rows);',
    '  items.reduce<string[]>((out, item) => [...out, item], []);',
    '  const table = { ...data, fixed: "x" };',
    '  Object.keys(table).reduce<string[]>((out, key) => [...out, key], []);',
    '  const mutable: Record<string, string> = { fixed: "x" };',
    '  const other = mutable;',
    '  Object.assign(other, data);',
    '  Object.values(mutable).reduce<string[]>((out, value) => [...out, value], []);',
    '  const fixed = { fixed: "x" };',
    '  Object.keys(fixed).reduce<string[]>((out, key) => [...out, key], []);',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [5, false],
    [7, false],
    [11, false],
    [13, true],
  ]);
});

test('an enum merged with a namespace can expose more entries than its enum members', () => {
  const source = `enum Channel { A, B }
    enum Extended { A, B }
    namespace Extended { export const a=1, b=2, c=3, d=4, e=5, f=6, g=7, h=8, i=9, j=10, k=11, l=12, m=13; }
    export function list() {
      Object.entries(Channel).reduce<string[]>((out, [name]) => [...out, name], []);
      Object.entries(Extended).reduce<string[]>((out, [name]) => [...out, name], []);
    }`;
  assert.deepEqual(reducerContexts(source), [
    [5, true],
    [6, false],
  ]);
});

test('a replacement enumeration method invalidates bounds for named object tables and enums', () => {
  const source = [
    'enum Channel { A, B }',
    'function list(rows: string[]) {',
    '  const options = { fixed: "x" };',
    '  Object.keys = () => rows;',
    '  Object.keys(options).reduce<string[]>((out, key) => [...out, key], []);',
    '  Object.keys(Channel).reduce<string[]>((out, key) => [...out, key], []);',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [5, false],
    [6, false],
  ]);
});

test('reducers over a constant lookup table or a const-asserted short list are contextual', () => {
  const files = {
    'constants.ts': [
      "export const LANGUAGE_CODES = ['de', 'en', 'fr', 'es', 'it', 'nl', 'pl', 'pt', 'ja', 'ko', 'zh'] as const;",
      'export const HEADER_CONFIG: Record<string, { required: boolean }> = { a: { required: true }, b: { required: false } };',
    ].join('\n'),
  };
  const source = [
    "import { LANGUAGE_CODES, HEADER_CONFIG } from './constants';",
    'export const instances = LANGUAGE_CODES.reduce((acc, code) => ({ ...acc, [code]: code }), {});',
    'export const headers = Object.entries(HEADER_CONFIG).reduce((acc, [name, header]) => ({ ...acc, [name]: header }), {});',
  ].join('\n');
  assert.deepEqual(reducerContexts(source, files), [
    [2, true],
    [3, true],
  ]);
});

test('a configuration-like name alone does not cap an accumulator reducer', () => {
  const source = [
    'export function copy(filters: string[], input: { options: string[] }, fixed: readonly [string, string]) {',
    '  const exact = fixed.reduce<string[]>((result, entry) => [...result, entry], []);',
    '  const named = filters.reduce<string[]>((result, entry) => [...result, entry], []);',
    '  const property = input.options.reduce<string[]>((result, entry) => [...result, entry], []);',
    '  return { exact, named, property };',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [2, true],
    [3, false],
    [4, false],
  ]);
});

test('reducers over a growing list stay reported at default level beside the bounded shapes', () => {
  const files = { 'constants.ts': 'export const HEADER_CONFIG: Record<string, number> = { a: 1 };' };
  const source = [
    "import { HEADER_CONFIG } from './constants';",
    'export function grow(ids: string[]) {',
    '  Object.keys(HEADER_CONFIG).push("x");',
    '  return ids.reduce((acc, id) => ({ ...acc, [id]: true }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source, files), [[4, false]]);
});

test('reducers over the entries of a small declared object type are contextual', () => {
  const source = [
    'interface Channels { email?: boolean; sms?: boolean; push?: boolean }',
    'export function toPreferences(channels: Channels) {',
    '  return Object.entries(channels).reduce((acc, [channel, enabled]) => ({ ...acc, [channel]: { enabled } }), {});',
    '}',
    'export function toIndexed(channels: Record<string, boolean>) {',
    '  return Object.entries(channels).reduce((acc, [channel, enabled]) => ({ ...acc, [channel]: { enabled } }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [3, true],
    [6, false],
  ]);
});

test('reducers over the arguments of a param decorator are contextual', () => {
  const source = [
    'declare function createParamDecorator(factory: (data: string[] | undefined, context: unknown) => unknown): unknown;',
    'export const Pick = createParamDecorator((data, context) => {',
    '  if (!data) return undefined;',
    '  return data.reduce((prev, curr) => ({ ...prev, [curr]: curr }), {});',
    '});',
    'export function pickAll(keys: string[]) {',
    '  return keys.reduce((prev, curr) => ({ ...prev, [curr]: curr }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [4, true],
    [7, false],
  ]);
});

test('reducers in a test source are contextual while server sources stay reported', () => {
  const source =
    'export const index = (names: string[]) => names.reduce((acc, name) => ({ ...acc, [name]: name }), {});';
  const contexts = (fileName: string) =>
    withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) =>
      analyzeFile(program, sourceFileOf(program, packagePath('test/performance/virtual-project', fileName)))
        .filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator')
        .map(({ contextualReason }) => Boolean(contextualReason)),
    );
  assert.deepEqual(contexts('helpers.spec.ts'), [true]);
  assert.deepEqual(contexts('service.ts'), [false]);
});

test('a top-level reduce runs once at module load and is contextual, while the same reduce in a function still reports', () => {
  const findings = copyingReducers(`
    declare const exportedNames: string[];
    export const atLoad = exportedNames.reduce<Record<string, boolean>>((acc, name) => ({ ...acc, [name]: true }), {});
    export function perRequest(names: string[]) {
      return names.reduce<Record<string, boolean>>((acc, name) => ({ ...acc, [name]: true }), {});
    }
  `);
  const [atLoad, perRequest] = findings;
  assert.match(reasonOf(atLoad), /once when the module loads/);
  assert.equal(perRequest.contextualReason, undefined);
});

test('a reduce in a JSX component module is contextual, while the same reduce in a server module still reports', () => {
  const source =
    'export const index = (names: string[]) => names.reduce((acc, name) => ({ ...acc, [name]: name }), {});';
  const contexts = (fileName: string) =>
    withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) =>
      analyzeFile(program, sourceFileOf(program, packagePath('test/performance/virtual-project', fileName)))
        .filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator')
        .map(({ contextualReason }) => Boolean(contextualReason)),
    );
  assert.deepEqual(contexts('Panel.tsx'), [true]);
  assert.deepEqual(contexts('panel.ts'), [false]);
});

test('copying earlier groups while flattening nested arrays remains visible in JSX and server modules', () => {
  const source = [
    'type Group = { rows: string[] } | { title: string };',
    'export function flatten(groups: Group[]) {',
    '  return groups.reduce<string[]>((all, group) => {',
    "    if ('rows' in group) return [...all, ...group.rows];",
    '    return [...all, group.title];',
    '  }, []);',
    '}',
    'export function append(groups: Group[]) {',
    '  return groups.reduce<string[]>((all, group) => {',
    "    if ('rows' in group) for (const row of group.rows) all.push(row);",
    '    else all.push(group.title);',
    '    return all;',
    '  }, []);',
    '}',
  ].join('\n');
  for (const file of ['components/Panel.tsx', 'server.ts']) {
    withProgram('export {};', { [file]: source }, (program) => {
      const input = sourceFileOf(program, packagePath('test/performance/virtual-project', file));
      const copies = analyzeFile(program, input).filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
      assert.deepEqual(
        copies.map(({ line }) => line),
        [4],
        file,
      );
      assert.equal(copies[0].contextualReason, undefined, file);
    });
  }
});

test('UI reducers need nested arrays from the current item before overriding UI context', () => {
  const source = [
    'type Group = { rows: readonly string[] };',
    'export function flatten(groups: Group[], fixed: [Group, Group], extra: string[]) {',
    '  groups.reduce<string[]>((acc, item) => [...acc, ...extra], []);',
    '  groups.reduce<Group[]>((acc, item) => [...acc, item], []);',
    '  fixed.reduce<string[]>((acc, item) => [...acc, ...item.rows], []);',
    '  [groups[0], groups[1], ...[]].reduce<string[]>((acc, item) => [...acc, ...item.rows], []);',
    '  groups.reduce<string[]>((acc, item) => [...acc, ...item.rows], []);',
    '}',
    'export function flattenOther(items: { rows: [string, string] }[], loose: any[], lists: string[][]) {',
    '  items.reduce<string[]>((acc, item) => [...acc, ...item.rows], []);',
    '  loose.reduce<string[]>((acc, item) => [...acc, ...item.rows], []);',
    '  lists.reduce<string[]>((acc, item) => [...acc, ...item], []);',
    '  const [a, b, c, d, e, f, g, h, i] = lists;',
    '  [a, b, c, d, e, f, g, h, i].reduce<string[]>((acc, item) => [...acc, ...item], []);',
    '  lists.reduce<string[]>((acc, item) => { item = []; return [...acc, ...item]; }, []);',
    '}',
    'export function replace(groups: Group[]) {',
    '  return groups.reduce<string[]>((acc, item) => { item = { rows: [] }; return [...acc, ...item.rows]; }, []);',
    '}',
  ].join('\n');
  const file = 'components/List.tsx';
  withProgram('export {};', { [file]: source }, (program) => {
    const input = sourceFileOf(program, packagePath('test/performance/virtual-project', file));
    const copies = analyzeFile(program, input).filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
    assert.deepEqual(
      copies.map(({ line }) => line),
      [3, 4, 5, 6, 7, 10, 11, 12, 14, 15, 18],
    );
    assert.deepEqual(
      copies.filter(({ contextualReason }) => !contextualReason).map(({ line }) => line),
      [7, 12],
    );
  });
});

test('a reduce whose object accumulator is typed with fixed named keys is contextual, while an indexed accumulator still reports', () => {
  const source = [
    "enum Channel { Email = 'email', Sms = 'sms' }",
    'type ChannelSettings = Record<Channel, { enabled: boolean }>;',
    'export function toSettings(entries: [string, boolean][]) {',
    '  return entries.reduce((acc, [channel, enabled]) => ({ ...acc, [channel]: { enabled } }), {} as ChannelSettings);',
    '}',
    'export function toIndexed(entries: [string, boolean][]) {',
    '  return entries.reduce<Record<string, boolean>>((acc, [channel, enabled]) => ({ ...acc, [channel]: enabled }), {});',
    '}',
    'export function toUntyped(names: string[]) {',
    '  return names.reduce((acc, name) => ({ ...acc, [name]: true }), {});',
    '}',
    'export function toList(names: string[]) {',
    '  return names.reduce((acc, name) => [...acc, name], [] as string[]);',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [4, true],
    [7, false],
    [10, false],
    [13, false],
  ]);
});

test('a reduce whose accumulator type mixes named keys with an index signature still reports', () => {
  const source = [
    'interface Totals { count: number; [key: string]: number }',
    'export function toTotals(names: string[]) {',
    '  return names.reduce((acc, name) => ({ ...acc, [name]: 1 }), { count: 0 } as Totals);',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [[3, false]]);
});

test('a reduce over the properties of a JSON Schema object is contextual, while other property maps still report', () => {
  const source = [
    'type SchemaDto = { type?: string; required?: string[]; properties?: Record<string, SchemaDto | boolean> };',
    'type Lookup = { properties?: Record<string, number> };',
    'export function defaults(schema: SchemaDto | boolean) {',
    "  const properties = typeof schema === 'object' ? (schema.properties ?? {}) : {};",
    '  return Object.keys(properties).reduce((acc, key) => ({ ...acc, [key]: null }), {});',
    '}',
    'export function direct(schema: SchemaDto) {',
    '  return Object.entries(schema.properties ?? {}).reduce((acc, [key]) => ({ ...acc, [key]: null }), {});',
    '}',
    'export function indexed(lookup: Lookup) {',
    '  return Object.keys(lookup.properties ?? {}).reduce((acc, key) => ({ ...acc, [key]: null }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [
    [5, true],
    [8, true],
    [11, false],
  ]);
});

test('a reducer over a parameter is contextual only when every project caller passes a short array literal', () => {
  const files = {
    'callers.ts': [
      "import { optionKeys, pickKeys } from './main';",
      "export const posts = optionKeys({}, ['include', 'fields', 'formats']);",
      "export const pages = optionKeys({}, ['include']);",
      "export const fixed = pickKeys(['a', 'b']);",
      'export function fromRequest(names: string[]) { return pickKeys(names); }',
    ].join('\n'),
  };
  const source = [
    'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
    '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});',
    '}',
    'export function pickKeys(names: string[]) {',
    '  return names.reduce((memo, name) => ({ ...memo, [name]: true }), {});',
    '}',
    'export function uncalledKeys(names: string[]) {',
    '  return names.reduce((memo, name) => ({ ...memo, [name]: true }), {});',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source, files), [
    [2, true],
    [5, false],
    [8, false],
  ]);
  const renamed = {
    ...files,
    'renamed.ts': [
      "import { optionKeys as keysOf } from './main';",
      'export function fromRequest(names: string[]) { return keysOf({}, names); }',
    ].join('\n'),
  };
  assert.deepEqual(reducerContexts(source, renamed), [
    [2, false],
    [5, false],
    [8, false],
  ]);
});

test('a direct alias of a reducer function keeps it default, while a call result is not a rename', () => {
  const source = [
    'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
    '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});',
    '}',
  ].join('\n');
  const callers = {
    'callers.ts': [
      "import { optionKeys } from './main';",
      "export const posts = optionKeys({}, ['include', 'fields']);",
      "const pages = optionKeys({}, ['include']);",
      'const continued = optionKeys',
      "  ({}, ['fields']);",
      'const isFunction = optionKeys',
      '  instanceof Function;',
      'const hasKey = optionKeys',
      '  in {};',
      'const ratio = optionKeys',
      '  / 2;',
      'export { pages, continued, isFunction, hasKey, ratio };',
    ].join('\n'),
  };
  assert.deepEqual(reducerContexts(source, callers), [[2, true]]);
  const aliases = [
    'const other = optionKeys;',
    'let other = optionKeys',
    'var other = optionKeys;',
    'const other: typeof optionKeys = optionKeys;',
    'const other = optionKeys // shorter name',
    'const other = optionKeys /* shorter name */;',
    'const unrelated = 1, other = optionKeys;',
  ];
  for (const alias of aliases) {
    const aliased = {
      ...callers,
      'aliased.ts': [
        "import { optionKeys } from './main';",
        alias,
        'export function fromRequest(names: string[]) { return other({}, names); }',
      ].join('\n'),
    };
    assert.deepEqual(reducerContexts(source, aliased), [[2, false]], alias);
  }
});

test('a reducer in a method whose string-literal name holds regex metacharacters is still analyzed', () => {
  const source = [
    'export class Keys {',
    "  'pick[keys'(names: string[]) {",
    '    return names.reduce((memo, name) => ({ ...memo, [name]: true }), {});',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(reducerContexts(source), [[3, false]]);
});

test('a reducer over a parameter is contextual when all callers in a sibling jsconfig use CommonJS require with short lists', async (context) => {
  const tsconfig = JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'commonjs', types: [] },
    include: ['utils/**/*.ts'],
  });
  const jsconfig = JSON.stringify({
    compilerOptions: { checkJs: true, module: 'commonjs', target: 'ES2022', moduleResolution: 'node' },
    include: ['endpoints/**/*.js'],
  });
  const cacheKeys = [
    'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
    '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});',
    '}',
  ].join('\n');
  const pagesJs = [
    "const { optionKeys } = require('../utils/cache-keys');",
    "export function read(frame) { return optionKeys(frame, ['include', 'fields', 'formats']); }",
  ].join('\n');
  const postsJs = [
    "const { optionKeys } = require('../utils/cache-keys');",
    "export function browse(frame) { return optionKeys(frame, ['include', 'filter', 'fields', 'formats']); }",
  ].join('\n');
  const isNative = process.env.PERF_CHECK_TEST_NATIVE === '1';
  const scan = isNative
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;

  const cleanRoot = tempProject(context, {
    'tsconfig.json': tsconfig,
    'jsconfig.json': jsconfig,
    'utils/cache-keys.ts': cacheKeys,
    'endpoints/pages.js': pagesJs,
    'endpoints/posts.js': postsJs,
  });
  const cleanResult = scan({ project: [path.join(cleanRoot, 'tsconfig.json')], files: [] });
  assert.ok('findings' in cleanResult);
  const cleanFinding = cleanResult.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(cleanFinding);
  assert.ok(
    cleanFinding.contextualReason,
    'expected contextual finding when sibling jsconfig callers pass short lists',
  );

  const unboundedRoot = tempProject(context, {
    'tsconfig.json': tsconfig,
    'jsconfig.json': jsconfig,
    'utils/cache-keys.ts': cacheKeys,
    'endpoints/pages.js': pagesJs,
    'endpoints/posts.js': [
      "const { optionKeys } = require('../utils/cache-keys');",
      'export function browse(frame, names) { return optionKeys(frame, names); }',
    ].join('\n'),
  });
  const unboundedResult = scan({ project: [path.join(unboundedRoot, 'tsconfig.json')], files: [] });
  assert.ok('findings' in unboundedResult);
  const unboundedFinding = unboundedResult.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(unboundedFinding);
  assert.equal(
    Boolean(unboundedFinding.contextualReason),
    false,
    'expected default finding when sibling jsconfig caller passes unbounded variable',
  );

  const renamedRoot = tempProject(context, {
    'tsconfig.json': tsconfig,
    'jsconfig.json': jsconfig,
    'utils/cache-keys.ts': cacheKeys,
    'endpoints/pages.js': pagesJs,
    'endpoints/posts.js': [
      "const { optionKeys: keysOf } = require('../utils/cache-keys');",
      'export function browse(frame, names) { return keysOf(frame, names); }',
    ].join('\n'),
  });
  const renamedResult = scan({ project: [path.join(renamedRoot, 'tsconfig.json')], files: [] });
  assert.ok('findings' in renamedResult);
  const renamedFinding = renamedResult.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(renamedFinding);
  assert.equal(
    Boolean(renamedFinding.contextualReason),
    false,
    'expected default finding when sibling jsconfig caller renames via CommonJS destructuring',
  );

  const quotedRenameRoot = tempProject(context, {
    'tsconfig.json': tsconfig,
    'jsconfig.json': jsconfig,
    'utils/cache-keys.ts': cacheKeys,
    'endpoints/pages.js': pagesJs,
    'endpoints/posts.js': [
      "const { 'optionKeys': keysOf } = require('../utils/cache-keys');",
      'export function browse(frame, names) { return keysOf(frame, names); }',
    ].join('\n'),
  });
  const quotedRenameResult = scan({ project: [path.join(quotedRenameRoot, 'tsconfig.json')], files: [] });
  assert.ok('findings' in quotedRenameResult);
  const quotedRenameFinding = quotedRenameResult.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(quotedRenameFinding);
  assert.equal(
    Boolean(quotedRenameFinding.contextualReason),
    false,
    'expected default finding when a sibling jsconfig caller renames through a quoted destructuring key',
  );
});

test('a jsconfig without allowJs still supplies its JavaScript callers', async (context) => {
  const root = tempProject(context, {
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'commonjs', types: [] },
      include: ['utils/**/*.ts'],
    }),
    'jsconfig.json': JSON.stringify({ compilerOptions: { module: 'commonjs' }, include: ['endpoints/**/*.js'] }),
    'utils/cache-keys.ts': [
      'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
      '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});',
      '}',
    ].join('\n'),
    'endpoints/pages.js': [
      "const { optionKeys } = require('../utils/cache-keys');",
      "export function read(frame) { return optionKeys(frame, ['include', 'fields']); }",
    ].join('\n'),
  });
  const isNative = process.env.PERF_CHECK_TEST_NATIVE === '1';
  const scan = isNative
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;
  const result = scan({ project: [path.join(root, 'tsconfig.json')], files: [] });
  assert.ok('findings' in result);
  const finding = result.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.ok(finding);
  assert.ok(finding.contextualReason, 'expected the jsconfig short-list caller to make the finding contextual');
});

test('a sibling jsconfig caller hidden by an alias or an export list keeps a reducer default', async (context) => {
  const tsconfig = JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'commonjs', types: [] },
    include: ['utils/**/*.ts'],
  });
  const jsconfig = (extra: Record<string, unknown> = {}) =>
    JSON.stringify({
      compilerOptions: { checkJs: true, module: 'commonjs', target: 'ES2022', moduleResolution: 'node', ...extra },
      include: ['endpoints/**/*.js'],
    });
  const reducer = '  return options.reduce((memo, option) => ({ ...memo, [option]: frame[option] }), {});';
  const exportedKeys = [
    'export function optionKeys(frame: Record<string, unknown>, options: string[]) {',
    reducer,
    '}',
  ].join('\n');
  const pagesJs = [
    "const { optionKeys } = require('../utils/cache-keys');",
    "export function read(frame) { return optionKeys(frame, ['include', 'fields', 'formats']); }",
  ].join('\n');
  const variants = [
    {
      label: 'a computed destructuring key',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs:
        "const { ['optionKeys']: keysOf } = require('../utils/cache-keys');\nexport function browse(frame, names) { return keysOf(frame, names); }",
    },
    {
      label: 'a required property stored in a local',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs:
        "const keysOf = require('../utils/cache-keys').optionKeys;\nexport function browse(frame, names) { return keysOf(frame, names); }",
    },
    {
      // `noResolve` leaves the require untyped, so only the file path ties the caller to the declaration.
      label: 'an export list with an untyped require',
      cacheKeys: [
        'function optionKeys(frame: Record<string, unknown>, options: string[]) {',
        reducer,
        '}',
        'export { optionKeys };',
      ].join('\n'),
      jsconfig: jsconfig({ noResolve: true }),
      postsJs:
        "const { optionKeys } = require('../utils/cache-keys');\nexport function browse(frame, names) { return optionKeys(frame, names); }",
    },
    {
      label: 'a multiline required property alias',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        'const keysOf =',
        "  require('../utils/cache-keys')",
        '    .optionKeys;',
        'export function browse(frame, names) { return keysOf(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a bracket required property alias',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        "const keysOf = require('../utils/cache-keys')['optionKeys'];",
        'export function browse(frame, names) { return keysOf(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a variable computed destructuring key',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        "const key = 'optionKeys';",
        "const { [key]: keysOf } = require('../utils/cache-keys');",
        'export function browse(frame, names) { return keysOf(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a destructured local require',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig({ noResolve: true }),
      postsJs: [
        "const utils = require('../utils/cache-keys');",
        'const { optionKeys } = utils;',
        'export function browse(frame, names) { return optionKeys(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a bare package require',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        "const { optionKeys } = require('cache-keys');",
        'export function browse(frame, names) { return optionKeys(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'a same-named required property',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig({ noResolve: true }),
      postsJs: [
        "const optionKeys = require('../utils/cache-keys').optionKeys;",
        'export function browse(frame, names) { return optionKeys(frame, names); }',
      ].join('\n'),
    },
    {
      label: 'an optional call',
      cacheKeys: exportedKeys,
      jsconfig: jsconfig(),
      postsJs: [
        "const { optionKeys } = require('../utils/cache-keys');",
        'export function browse(frame, names) { return optionKeys?.(frame, names); }',
      ].join('\n'),
    },
  ];
  const isNative = process.env.PERF_CHECK_TEST_NATIVE === '1';
  const scan = isNative
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;
  for (const variant of variants) {
    const root = tempProject(context, {
      'tsconfig.json': tsconfig,
      'jsconfig.json': variant.jsconfig,
      'utils/cache-keys.ts': variant.cacheKeys,
      'endpoints/pages.js': pagesJs,
      'endpoints/posts.js': variant.postsJs,
    });
    const result = scan({ project: [path.join(root, 'tsconfig.json')], files: [] });
    assert.ok('findings' in result);
    const finding = result.findings.find(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
    assert.ok(finding, variant.label);
    assert.equal(Boolean(finding.contextualReason), false, `expected default finding for ${variant.label}`);
  }
});

test('a hand-written constant list of tens of entries bounds the reducer, a longer one or a mutated one does not', () => {
  const entries = (count: number) => Array.from({ length: count }, (_, index) => `'item${index}'`).join(', ');
  const reducer = (list: string, extra = '') => `
    const names = [${list}];
    ${extra}
    export const byName = () => names.reduce((all, name) => ({ ...all, [name]: name.length }), {});
  `;
  assert.deepEqual(reducerContexts(reducer(entries(30))), [[4, true]]);
  assert.deepEqual(reducerContexts(reducer(entries(65))), [[4, false]]);
  assert.deepEqual(reducerContexts(reducer(entries(30), 'names.push(...loadNames());')), [[4, false]]);
  assert.deepEqual(reducerContexts(reducer(`...loadNames(), ${entries(30)}`)), [[4, false]]);
});
