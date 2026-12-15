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
