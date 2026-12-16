import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

function reasons(source: string) {
  return lint(source)
    .filter((finding) => finding.ruleId === 'reduce-copy-accumulator')
    .map((finding) => finding.contextualReason);
}

test('unknown field names still grow an accumulator when their values are undefined', () => {
  const source = `
    export function selectedCounts(fields: string[], total: number, filtered: number) {
      const values = fields.map(field => field === 'total' ? total : field === 'filtered' ? filtered : undefined);
      return values.reduce((counts, value, index) => ({ ...counts, [fields[index]]: value }), {});
    }
  `;
  assert.deepEqual(reasons(source), [undefined]);
});

test('schema projections select one external where clause, while row and query batches stay actionable', () => {
  const source = `
    import type { ColumnMetadata as Field, Row } from './schema';
    export function conditions(fields: Field[], lookup: any) {
      return fields.reduce((out, field) => {
        if (isComposite(field.type)) {
          return [...out, ...Object.entries(expand(lookup.where[field.name]))];
        }
        return [...out, [field.name, lookup.where[field.name]]];
      }, [] as unknown[]);
    }
  `;
  assert.match(reasons(source)[0] ?? '', /schema fields/);
  for (const variant of [
    source.replace('fields: Field[]', 'fields: Row[]'),
    source.replaceAll('lookup.where', 'field.where'),
    source.replaceAll('lookup.where', 'lookup.values'),
    source.replace('if (isComposite', 'db.findMany({ where: field }); if (isComposite'),
    source.replace(
      'return [...out, [field.name, lookup.where[field.name]]]',
      'return [...out, db.findMany({ where: field })]',
    ),
  ]) {
    assert.deepEqual(reasons(variant), [undefined]);
  }
});

test('named field tuples stay actionable when variadic or extended before projection', () => {
  const results = reasons(`
    type Field = {name: string; values: string[]};
    interface Row { fixed: [Field]; dynamic: [Field, ...Field[]]; }
    export function project(row: Row, field: Field) {
      row.fixed.reduce((out, item) => ({...out, [item.name]: item.values[0]}), {});
      row.dynamic.reduce((out, item) => ({...out, [item.name]: item.values[0]}), {});
      row.fixed.push(field);
      row.fixed.reduce((out, item) => ({...out, [item.name]: item.values[0]}), {});
    }
  `);
  assert.match(results[0] ?? '', /short tuple/);
  assert.deepEqual(results.slice(1), [undefined, undefined]);
});

test('only source module patterns matched by glob receive loader context', () => {
  const results = reasons(`
    import * as glob from 'glob';
    export function modules(patterns: string[], extensions = ['.js', '.ts']) {
      const files = patterns.reduce((out, pattern) => { return out.concat(glob.sync(pattern)); }, [] as string[]);
      return files.filter(file => extensions.some(ext => file.endsWith(ext)));
    }
    export function search(patterns: string[], extensions = ['.js']) {
      return patterns.reduce((out, pattern) => { return out.concat(glob.sync(pattern)); }, [] as string[]);
    }
    export function other(patterns: string[], extensions = ['.js'], glob: any) {
      const files = patterns.reduce((out, pattern) => { return out.concat(glob.sync(pattern)); }, [] as string[]);
      return files.filter(file => extensions.some(ext => file.endsWith(ext)));
    }
  `);
  assert.match(results[0] ?? '', /glob pattern/);
  assert.deepEqual(results.slice(1), [undefined, undefined]);
});

test('method docs must come from an imported registry', () => {
  const results = reasons(`
    import { registry } from 'plugins';
    export function docs(list: any[], type: string) {
      const selected = registry.find(item => item.type === type);
      const other = list.find(item => item.type === type);
      Object.entries(selected.methods).reduce((out, [key, fn]) => { return {...out, [key]: fn.doc}; }, {});
      Object.entries(other.methods).reduce((out, [key, fn]) => { return {...out, [key]: fn.doc}; }, {});
      Object.entries(selected.methods).reduce((out, [key, fn]) => { return {...out, [key]: fn}; }, {});
    }
  `);
  assert.match(results[0] ?? '', /method documentation/);
  assert.deepEqual(results.slice(1), [undefined, undefined]);
});

test('only a filesystem separator paired with path construction gives path depth context', () => {
  const results = reasons(`
    import * as paths from 'node:path';
    export function parse(text: string) {
      const parts = text.split(paths.sep).filter(Boolean);
      parts.reduce((out, key) => [...out, paths.join(out.at(-1) ?? '', key)], [] as string[]);
      text.split(',').reduce((out, key) => [...out, paths.join('', key)], [] as string[]);
      text.split(paths.sep).reduce((out, key) => [...out, key], [] as string[]);
      text.split(paths.sep).reduce((out, key) => [...out, paths.join('base', key)], [] as string[]);
    }
    export function parseOther(text: string, paths: { sep: string; join(key: string): string }) {
      text.split(paths.sep).reduce((out, key) => [...out, paths.join(key)], [] as string[]);
    }
  `);
  assert.match(results[0] ?? '', /path depth/);
  assert.deepEqual(results.slice(1), [undefined, undefined, undefined, undefined]);
});

test('separator trimming needs a menu item contract', () => {
  const results = reasons(`
    type Item = { title: string; name: string; shortcut?: string; icon?: string };
    export function trim(items: Item[], rows: {name: string}[]) {
      items.reduce((out, item) => {
        if (item.name === 'separator' && out.at(-1)?.name === 'separator') return out;
        return [...out, item];
      }, [] as Item[]);
      rows.reduce((out, item) => {
        if (item.name === 'separator' && out.at(-1)?.name === 'separator') return out;
        return [...out, item];
      }, [] as {name: string}[]);
    }
  `);
  assert.match(results[0] ?? '', /menu/);
  assert.deepEqual(results.slice(1), [undefined]);
});

test('plugin aggregation needs extension metadata on the filtered elements', () => {
  const results = reasons(`
    type Extension = { name: string; defaultOptions: object; plugins: string[] };
    export class Manager {
      extensions: Extension[] = [];
      get plugins() {
        return this.extensions.filter(ext => 'plugins' in ext)
          .reduce((all, { plugins }) => [...all, ...plugins], [] as string[]);
      }
    }
    export class Rows {
      rows: { plugins: string[] }[] = [];
      get plugins() {
        return this.rows.filter(row => 'plugins' in row)
          .reduce((all, { plugins }) => [...all, ...plugins], [] as string[]);
      }
    }
  `);
  assert.match(results[0] ?? '', /registered extensions/);
  assert.deepEqual(results.slice(1), [undefined]);
});

test('shortcut maps need a short declared option list and a keyboard modifier', () => {
  const results = reasons(`
    const bindings = [1, 2, 3];
    export class Editor {
      options: {keys: number[], other: number[]};
      get defaultOptions() { return { keys: bindings }; }
      create() {
        this.options.keys.reduce((map, key) => ({ ...map, [\`Ctrl-\${key}\`]: true }), {});
        this.options.other.reduce((map, key) => ({ ...map, [\`Ctrl-\${key}\`]: true }), {});
        this.options.keys.reduce((map, key) => ({ ...map, [\`id-\${key}\`]: true }), {});
      }
    }
  `);
  assert.match(results[0] ?? '', /keyboard shortcuts/);
  assert.deepEqual(results.slice(1), [undefined, undefined]);
});

test('guarded transforms of seed properties do not grow the result with the input', () => {
  const source = `
    export function transform(attributes: Record<string, unknown>, contexts: Record<string, boolean>, fields: { name:string }[]) {
      Object.entries(contexts).reduce((out, [key, enabled]) => {
        const value = out[key];
        return typeof value === 'string' && enabled ? { ...out, [key]: value.trim() } : out;
      }, attributes);
      fields.reduce((out, {name}) => {
        const previous = out[name];
        if (!Array.isArray(previous)) return out;
        return { ...out, [name]: previous.filter(Boolean) };
      }, attributes);
    }
  `;
  const results = reasons(source);
  assert.equal(results.length, 2);
  for (const result of results) assert.match(result ?? '', /existing string or array/);
  assert.deepEqual(reasons(source.replace('out[key]', 'attributes[key]').replace('!Array.isArray', 'Array.isArray')), [
    undefined,
    undefined,
  ]);
  assert.deepEqual(
    reasons(
      source
        .replace('[key]:', '[key + enabled]:')
        .replace('return { ...out, [name]', 'name += "x"; return { ...out, [name]'),
    ),
    [undefined, undefined],
  );
});

test('guarded updates still copy a whole runtime dictionary for each of its keys', () => {
  const source = `
    export function transform(records: Record<string, unknown>, contexts: Record<string, unknown>) {
      const alias = records;
      const keys = Object.keys(records);
      return Object.keys(records).reduce((out, key) => {
        const value = out[key];
        return typeof value === 'string' ? { ...out, [key]: value.trim() } : out;
      }, records);
    }
  `;
  for (const input of ['Object.keys(records)', 'Object.keys(alias)', 'keys', 'Object.keys(records).filter(Boolean)']) {
    assert.deepEqual(reasons(source.replace('return Object.keys(records)', 'return ' + input)), [undefined]);
  }
  assert.deepEqual(reasons(source.replace('}, records);', '}, alias);')), [undefined]);
  assert.deepEqual(
    reasons(source.replace('return Object.keys(records)', 'contexts = records; return Object.keys(contexts)')),
    [undefined],
  );
});

test('relation field maps require a model attribute filter and unchanged key-value pairs', () => {
  const source = `
    export function select(attributes: Record<string, any>) {
      return Object.entries(attributes)
        .filter(([, attribute]) => attribute.type === 'relation' && attribute.owner)
        .reduce((out, [key, value]) => ({ ...out, [key]: value }), {});
    }
  `;
  assert.match(reasons(source)[0] ?? '', /relation attributes/);
  assert.deepEqual(reasons(source.replace("'relation'", "'purchase'")), [undefined]);
  assert.deepEqual(reasons(source.replace('[key]:', '[value.id]:')), [undefined]);
});

test('metadata key assertions require values projected with the same key', () => {
  const source = `
    import type { MetadataEntity, EntityMaps } from './schema';
    export function project({fields, entity}: {fields: (keyof MetadataEntity)[]; entity: MetadataEntity}, maps: EntityMaps) {
      fields.reduce((out, field) => ({ ...out, [field]: serialize(entity[field]) }), {});
      const names = Object.keys(maps) as (keyof EntityMaps)[];
      names.reduce((out, name) => ({ ...out, [name]: maps[name].from }), {});
    }
  `;
  const results = reasons(source);
  assert.equal(results.length, 2);
  for (const result of results) assert.match(result ?? '', /declared metadata/);
  assert.deepEqual(reasons(source.replace('entity[field]', 'entity.id').replace('maps[name]', 'entity[name]')), [
    undefined,
    undefined,
  ]);
  const dictionary = source.replace(
    "import type { MetadataEntity, EntityMaps } from './schema';",
    'type MetadataEntity = Record<string, number>; type EntityMaps = Record<string, {from:string}>;',
  );
  assert.deepEqual(reasons(dictionary), [undefined, undefined]);
});

test('workflow options require named option rows from the workflow API', () => {
  const source = `
    import type { IExecuteFunctions } from 'n8n-workflow';
    export function read(ctx: IExecuteFunctions, index: number) {
      const options = ctx.getNodeParameter('options', index, {});
      const { items } = options.metadata as {items: {name: string;value: string}[]};
      return items.reduce((out, {name, value}) => ({...out, [name]: value}), {});
    }
  `;
  assert.match(reasons(source)[0] ?? '', /workflow node/);
  assert.deepEqual(reasons(source.replace("'options'", "'records'")), [undefined]);
  assert.deepEqual(reasons(source.replace("'n8n-workflow'", "'other'")), [undefined]);
});

test('plugin and input rule aggregation follows extension registrations only', () => {
  const source = `
    type Extension = {plugins: string[], inputRules(): string[]};
    export class Manager {
      extensions: Extension[] = [];
      get plugins() {
        return this.extensions.filter(ext => ext.plugins)
          .reduce((out, ext) => {
            const plugins = ext.plugins;
            return [...out,...plugins];
          }, [] as string[]);
      }
      inputRules() {
        const groups = this.extensions.map(ext => ext.inputRules());
        return [...groups].reduce((out, rules) => [...out,...rules], []);
      }
    }
  `;
  const results = reasons(source);
  assert.equal(results.length, 2);
  for (const result of results) assert.match(result ?? '', /registered extensions/);
  assert.deepEqual(reasons(source.replaceAll('Extension', 'Row')), [undefined, undefined]);
});
