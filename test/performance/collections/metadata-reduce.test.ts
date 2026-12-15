import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

function copyReasons(source: string, locations: [number, number][]) {
  const reports = lint(source).filter(({ ruleId }) => ruleId === 'reduce-copy-accumulator');
  assert.deepEqual(
    reports.map(({ line, column }) => [line, column]),
    locations,
  );
  return reports.map(({ contextualReason }) => contextualReason);
}

test('option-state updates distinguish action pages from caller-sized batches', () => {
  const reasons = copyReasons(
    `
    'use client';
    type Option = {label: string; value: string; options?: Option[]};
    type Page = {docs: Option[]; limit: number; totalPages: number; hasNextPage: boolean};
    type Action = {type: 'add'; page: Page; batch: {docs: Option[]}} | {type: 'clear'};
    export const update = (state: Option[], action: Action): Option[] => {
      if (action.type === 'clear') return [];
      const { page, batch } = action;
      const options = page.docs.reduce((out, entry) => [...out, entry], [] as Option[]);
      const rows = batch.docs.reduce((out, entry) => [...out, entry], [] as Option[]);
      return [...state, ...options, ...rows];
    };
  `,
    [
      [9, 57],
      [10, 55],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false]);
});

test('a localized breadcrumb formatter differs from serializing an arbitrary list', () => {
  const source = `
    import type { IntlShape } from 'react-intl';
    export const crumb = (parts: string[]) =>
      parts.reduce((out, part) => [...out, part.trim()], [] as string[]).join(' › ');
    export const csv = (parts: string[]) =>
      parts.reduce((out, part) => [...out, part.trim()], [] as string[]).join(',');
  `;
  const positions: [number, number][] = [
    [4, 36],
    [6, 36],
  ];
  assert.deepEqual(copyReasons(source, positions).map(Boolean), [true, false]);
  assert.deepEqual(copyReasons(source.replace('react-intl', 'other'), positions).map(Boolean), [false, false]);
});

test('model attribute projections require metadata at every local call', () => {
  const reasons = copyReasons(
    `
    type Model = { uid: string; indexes: string[]; foreignKeys: string[]; tableName: string; attributes: Record<string, unknown> };
    const fields = (input: Record<string, unknown>) =>
      Object.entries(input).reduce((out, [key]) => ({ ...out, [key]: true }), {});
    const mixed = (input: Record<string, unknown>) =>
      Object.entries(input).reduce((out, [key]) => ({ ...out, [key]: true }), {});
    export function render(model: Model, row: { attributes: Record<string, unknown> }) {
      return [fields(model.attributes), mixed(model.attributes), mixed(row.attributes)];
    }
  `,
    [
      [4, 55],
      [6, 55],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false]);
});

test('groups of model identifiers and conditionally registered literal names exclude runtime lists', () => {
  const reasons = copyReasons(
    `
    type Model = { uid: string; attributes: object; indexes: string[]; foreignKeys: string[] };
    const counts = (keys: string[]) => keys.reduce((out, key) => ({ ...out, [key]: 0 }), {});
    const runtime = (keys: string[]) => keys.reduce((out, key) => ({ ...out, [key]: 0 }), {});
    export function setup(models: Model[], dynamic: string) {
      const ids = models.map(model => model.uid);
      const optional: string[] = [];
      if (dynamic) { optional.push('cache'); }
      const rows: string[] = [];
      if (dynamic) { rows.push(dynamic); }
      return [counts([...ids]), counts(optional), runtime([...ids]), runtime(rows)];
    }
  `,
    [
      [3, 69],
      [4, 70],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false]);
});

test('typed extension lookups differ from arbitrary arrays of callbacks', () => {
  const reasons = copyReasons(
    `
    import get from 'lodash/get';
    type Factory = () => string[];
    type Group = { form: { sections: Factory[] } };
    class Registry {
      types!: { component: Group; contentType: Group; attribute: Record<string, Group> };
      load(path: string[], callbacks: Factory[]) {
        const handlers = get(this.types, [...path, 'form', 'sections'], []) as Factory[];
        const configured = handlers.reduce((all, fn) => [...all, ...fn()], [] as string[]);
        const runtime = callbacks.reduce((all, fn) => [...all, ...fn()], [] as string[]);
        return [configured, runtime];
      }
    }
  `,
    [
      [9, 58],
      [10, 56],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false]);
});

test('recursive field declarations are contextual, but lists of runtime objects stay actionable', () => {
  const reasons = copyReasons(
    `
    class Field {
      propertyName = '';
      propertyPath = '';
      columns: string[] = [];
      relations: string[] = [];
      children: Field[] = [];
      build() {
        return this.children.reduce((all, child) => all.concat(child.columns), this.columns);
      }
    }
    export function query(rows: Field[], result: { children: Field[] }) {
      rows.reduce((all, item) => all.concat(item.columns), [] as string[]);
      return result.children.reduce((all, item) => all.concat(item.columns), [] as string[]);
    }
  `,
    [
      [9, 53],
      [13, 34],
      [14, 52],
    ],
  );
  assert.match(reasons[0] ?? '', /field declarations/);
  assert.deepEqual(reasons.slice(1), [undefined, undefined]);
});

test('a declared column selector is distinct from runtime lists resolving the same descriptors', () => {
  const reasons = copyReasons(
    `
    type Column = { databaseName: string; propertyName: string; propertyPath: string };
    declare function resolve(name: string): Column[];
    export class Index {
      target = '';
      columns: Column[] = [];
      fields?: string[] | (() => string[]);
      build() {
        if (this.fields) {
          let paths: string[] = [];
          paths = Array.isArray(this.fields) ? this.fields : this.fields();
          this.columns = paths.map(resolve).reduce((all, group) => all.concat(group));
        }
      }
      query(names: string[]) {
        let paths: string[] = [];
        paths = names;
        this.columns = paths.map(resolve).reduce((all, group) => all.concat(group));
      }
    }
  `,
    [
      [12, 68],
      [18, 66],
    ],
  );
  assert.match(reasons[0] ?? '', /field declarations/);
  assert.equal(reasons[1], undefined);
});

test('schema groups and tabs are contextual but runtime field lists stay actionable', () => {
  const reasons = copyReasons(
    `
    type Field = {admin: object} & ({ type: 'group'; fields: Field[] } | { type: 'tabs'; tabs: Tab[] });
    type Tab = { admin: object; fields: Field[] };
    export function build(fields: Field[], group: Extract<Field, { type: 'tabs' }>, data: { tabs: Tab[] }) {
      fields.reduce((all, field) => all.concat(field.type === 'group' ? field.fields : []), [] as Field[]);
      group.tabs.reduce((all, tab) => all.concat(tab.fields), [] as Field[]);
      data.tabs.reduce((all, tab) => all.concat(tab.fields), [] as Field[]);
    }
  `,
    [
      [5, 37],
      [6, 39],
      [7, 38],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, true, false]);
});

test('schema attributes require typed declaration variants and exclude runtime dictionaries', () => {
  const reasons = copyReasons(
    `
    type Attribute = { writable?: boolean; visible?: boolean } & (
      { type: 'component'; component: string } | { type: 'relation'; relation: string }
    );
    type RecordData = { type: string; writable: boolean; visible: boolean };
    export function project(attributes: Record<string, Attribute>, rows: Record<string, RecordData>, mixed: Record<string, unknown>) {
      Object.entries(attributes).filter(([, field]) => field.visible).reduce((out, [name]) => ({ ...out, [name]: true }), {});
      Object.keys(rows).reduce((out, name) => ({ ...out, [name]: rows[name].visible }), {});
      Object.entries(mixed).reduce((out, [name, value]) => ({ ...out, [name]: value }), {});
    }
  `,
    [
      [7, 98],
      [8, 50],
      [9, 63],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false, false]);
});

test('edit and list descriptors must match the layouts on the owning configuration', () => {
  const reasons = copyReasons(
    `
    type Options = Record<string, { edit: object; list: object }>;
    type Config = { settings: object; layouts: { edit: string[]; list: string[] }; options: Options };
    export function mapFields(config: Config, runtime: { settings: object; layouts: string[]; options: Options }) {
      Object.entries(config.options).reduce((out, [key, item]) => ({ ...out, [key]: item.edit }), {});
      Object.entries(runtime.options).reduce((out, [key, item]) => ({ ...out, [key]: item.edit }), {});
    }
  `,
    [
      [5, 70],
      [6, 71],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false]);
});

test('configured locales and schema components keep ordinary runtime arrays actionable', () => {
  const reasons = copyReasons(
    `
    type Field = { type: string; visible: boolean; required: boolean; configurable: boolean; writable: boolean; components?: string[] };
    type Localization = { localeCodes: string[]; locales: string[]; defaultLocale: string };
    export function index(config: Localization, field: Field, runtime: { localeCodes: string[]; components: string[] }) {
      config.localeCodes.reduce((out, code) => ({ ...out, [code]: true }), {});
      (field.components || []).reduce((out, key) => ({ ...out, [key]: true }), {});
      runtime.localeCodes.reduce((out, code) => ({ ...out, [code]: true }), {});
      runtime.components.reduce((out, key) => ({ ...out, [key]: true }), {});
    }
  `,
    [
      [5, 51],
      [6, 56],
      [7, 52],
      [8, 50],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, true, false, false]);
});

test('generated type members require the TypeScript factory rather than a similarly named runtime method', () => {
  const reasons = copyReasons(
    `
    import * as ts from 'typescript';
    const { factory } = ts;
    export function generate(schema: Record<string, string>, runtime: { createTypeLiteralNode(values: string[]): unknown }) {
      const entries = Object.entries(schema).sort();
      const members = entries.reduce((out, [key]) => [...out, factory.createPropertyDeclaration(undefined, key)], [] as any[]);
      const values = Object.entries(schema).sort().reduce((out, [key]) => [...out, key], [] as string[]);
      return [factory.createTypeLiteralNode(members), runtime.createTypeLiteralNode(values)];
    }
  `,
    [
      [6, 55],
      [7, 76],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false]);
});

test('a polymorphic field declares relation targets independently of the selected records', () => {
  const reasons = copyReasons(
    `
    type Selection = { hasMany: true; value: string[] } | { hasMany: false; value: string };
    export function map({ relationTo, value }: { relationTo: string[] } & Selection) {
      relationTo.reduce((out, key) => ({ ...out, [key]: [] }), {});
      if (Array.isArray(value)) value.reduce((out, key) => ({ ...out, [key]: [] }), {});
    }
    export function runtime({ relationTo }: { relationTo: string[] }) {
      relationTo.reduce((out, key) => ({ ...out, [key]: [] }), {});
    }
  `,
    [
      [4, 42],
      [5, 63],
      [8, 42],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false, false]);
});

test('router factories must return the registered router type', () => {
  const reasons = copyReasons(
    `
    interface Router { routes: string[]; prefix?: string; type: string }
    type Registry<T> = Record<string, Router | (() => T)>;
    export function resolve(routers: Registry<Router>, runtime: Registry<string>) {
      const entries = Object.entries(routers);
      entries.reduce((out, [name]) => ({ ...out, [name]: true }), {});
      Object.entries(runtime).reduce((out, [name]) => ({ ...out, [name]: true }), {});
    }
  `,
    [
      [6, 42],
      [7, 58],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false]);
});

test('per-entry options need the corresponding configuration key on the output', () => {
  const reasons = copyReasons(
    `
    type Plugins = { config: object; enabled?: boolean; collections: Partial<Record<string, true | { region: string }>> };
    export function prepare(options: Plugins) {
      const prepared: Plugins['collections'] = Object.entries(options.collections).reduce((out, [name]) => ({ ...out, [name]: true }), {});
      const keys = Object.entries(options.collections).reduce((out, [name]) => ({ ...out, [name]: true }), {});
      return { prepared, keys };
    }
  `,
    [
      [4, 111],
      [5, 83],
    ],
  );
  assert.deepEqual(reasons.map(Boolean), [true, false]);
});
