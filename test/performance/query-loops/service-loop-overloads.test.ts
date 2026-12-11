import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { relatedOf } from '../../types/finding-related.js';

test('a service loop follows the executable body of an overloaded Sequelize model wrapper', () => {
  const source = `import { Catalog, MemoryCatalog } from './catalog.js';
async function run(ids: string[]) {
  await Catalog.readMany(ids);
  for (const id of ids) {
    await Catalog.read(id);
    await MemoryCatalog.read(id);
  }
}`;
  const catalog = `import { Model } from 'sequelize';
export class Catalog extends Model {
  static read(id: string): Promise<object | null>;
  static read(id: string, scope: string): Promise<object | null>;
  static async read(id: string, scope = 'active') {
    const scoped = this.scope(scope);
    return scoped.findOne({ where: { id } });
  }
  static async readMany(ids: string[]) {
    return this.scope('active').findAll({ where: { id: ids } });
  }
}
export class MemoryCatalog {
  private static rows = new Map<string, object>();
  static read(id: string): Promise<object | null>;
  static read(id: string, scope: string): Promise<object | null>;
  static async read(id: string, scope = 'active') {
    return this.rows.get(scope + id) ?? null;
  }
}`;
  const declarations = `export class Model {
  static scope(name: string): typeof Model;
  static findOne(options: object): Promise<object | null>;
  static findAll(options: object): Promise<object[]>;
}`;
  const findings = lint(source, {
    'catalog.ts': catalog,
    'node_modules/sequelize/index.d.ts': declarations,
  }).filter((finding) => finding.ruleId === 'service-query-in-loop');
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [[5, 19]],
  );
  assert.match(findings[0].message, /scoped\.findOne/);
  assert.deepEqual(
    relatedOf(findings[0]).map(({ line, column }) => [line, column]),
    [[7, 19]],
  );
});

test('a service loop can prove inherited Sequelize scope reads without installed declarations', () => {
  const source = `import { Catalog, MemoryCatalog, OverrideCatalog, DerivedCatalog, PatchedCatalog, ConfiguredCatalog } from './catalog.js';
async function run(ids: string[]) {
  for (const id of ids) {
    await Catalog.read(id);
    await MemoryCatalog.read(id);
    await OverrideCatalog.read(id);
    await DerivedCatalog.read(id);
    await PatchedCatalog.read(id);
    await ConfiguredCatalog.read(id);
  }
}`;
  const catalog = `import { Model as SequelizeModel } from 'sequelize-typescript';
class Base extends SequelizeModel {}
class Intermediate extends Base {}
export class Catalog extends Intermediate {
  static read(id: string): Promise<object | null>;
  static read(id: string, scope: string): Promise<object | null>;
  static async read(id: string, scope = 'active') {
    const scoped = this.scope(scope);
    return await scoped.findOne({ where: { id } });
  }
}
class MemoryBase extends SequelizeModel {
  static findOne(options: object) { return options; }
}
export class MemoryCatalog extends MemoryBase {
  static async read(id: string) {
    const scoped = this.scope('active');
    return await scoped.findOne({ where: { id } });
  }
}
export class OverrideCatalog extends Base {
  static scope(name: string): any { return { findOne: () => name }; }
  static async read(id: string) {
    const scoped = this.scope('active');
    return await scoped.findOne({ where: { id } });
  }
}
export class DerivedCatalog extends Catalog {
  static scope(name: string): any { return { findOne: () => name }; }
}
export class PatchedCatalog extends Base {
  static async read(id: string) {
    const scoped = this.scope('active');
    scoped.findOne = () => id;
    return await scoped.findOne({ where: { id } });
  }
}
export class ConfiguredCatalog extends Base {
  static async read(id: string) {
    const scoped = this.scope('active');
    scoped.configure();
    return await scoped.findOne({ where: { id } });
  }
}`;
  const findings = lint(source, { 'catalog.ts': catalog }).filter(
    (finding) => finding.ruleId === 'service-query-in-loop',
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4],
  );
  assert.match(findings[0].message, /scoped\.findOne/);
  assert.deepEqual(
    relatedOf(findings[0]).map(({ line }) => line),
    [9],
  );
});

test('the source-only scope fallback rejects model class mutations and reassigned CommonJS bases', () => {
  const source = `import { Catalog, CallerPatched, FilePatched, BasePatched } from './catalog.js';
import { CommonJsCatalog } from './common.js';
Object.defineProperty(CallerPatched, 'scope', { value: () => ({ findOne: () => null }) });
async function run(ids: string[]) {
  for (const id of ids) {
    await Catalog.read(id);
    await CallerPatched.read(id);
    await FilePatched.read(id);
    await BasePatched.read(id);
    await CommonJsCatalog.read(id);
  }
}`;
  const model = (name: string, base: string) => `export class ${name} extends ${base} {
  static async read(id: string) { return await this.scope('active').findOne({ where: { id } }); }
}`;
  const catalog = `import { Model } from 'sequelize';
class PatchedBase extends Model {}
PatchedBase.findOne = () => null;
${model('Catalog', 'Model')}
${model('CallerPatched', 'Model')}
${model('FilePatched', 'Model')}
${model('BasePatched', 'PatchedBase')}
FilePatched.scope = () => ({ findOne: () => null });`;
  const common = `let { Model: Base } = require('sequelize');
class LocalBase { static scope() { return { findOne: () => null }; } }
Base = LocalBase;
${model('CommonJsCatalog', 'Base')}`;
  const findings = lint(source, { 'catalog.ts': catalog, 'common.ts': common }).filter(
    (finding) => finding.ruleId === 'service-query-in-loop',
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [6],
  );
});

test('a followed wrapper reports only its proven scope read and makes no round-trip count claim', () => {
  const source = `import { Catalog } from './catalog.js';
async function run(ids: string[]) {
  for (const id of ids) {
    await Catalog.read(id);
    await Catalog.nestedOnly(id);
  }
}`;
  const catalog = `import { Model } from 'sequelize';
export class Catalog extends Model {
  static async read(id: string) {
    await this.scope('active').findOne({ where: { id } });
    return this.readDetail(id);
  }
  static async nestedOnly(id: string) { return this.readDetail(id); }
  static async readDetail(id: string) {
    return await this.scope('detail').findOne({ where: { id } });
  }
}`;
  const findings = lint(source, { 'catalog.ts': catalog }).filter(
    (finding) => finding.ruleId === 'service-query-in-loop',
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4],
  );
  const [finding] = findings;
  assert.match(finding.message, /can run a database call while processing an item/);
  assert.match(finding.message, /listed operations may be incomplete/);
  assert.doesNotMatch(finding.message, /round trips?|at least|at most|up to/);
  const related = relatedOf(finding);
  assert.equal(related.length, 1);
  const [relatedSite] = related;
  assert.ok('message' in relatedSite && typeof relatedSite.message === 'string');
  assert.match(relatedSite.message, /`db\.findOne`/);
  assert.equal(relatedSite.line, 4);
});

test('lists nested scoped reads reached on a stable declaring class', () => {
  const source = `import { Catalog } from './catalog.js';
async function run(ids: string[]) {
  for (const id of ids) await Catalog.read(id);
}`;
  const catalog = `import { Model } from 'sequelize';
export class Catalog extends Model {
  static async read(id: string) {
    await this.scope('active').findOne({ where: { id } });
    return Catalog.readDetail(id);
  }
  static async readDetail(id: string) {
    return await this.scope('detail').findOne({ where: { id } });
  }
}`;
  const [finding] = lint(source, { 'catalog.ts': catalog }).filter(({ ruleId }) => ruleId === 'service-query-in-loop');
  assert.ok(finding);
  assert.deepEqual(
    relatedOf(finding).map(({ line }) => line),
    [4, 8],
  );
  assert.doesNotMatch(finding.message, /listed operations may be incomplete/);
});
