import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

function reasons(source: string) {
  return lint(source)
    .filter((finding) => finding.ruleId === 'reduce-copy-accumulator')
    .map((finding) => finding.contextualReason);
}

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
