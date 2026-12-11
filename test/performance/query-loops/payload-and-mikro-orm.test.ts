import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { tempProject } from '../../shared/temp-project.js';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';

function rule(findings: Finding[], ruleId: string) {
  return findings.filter((finding: Finding) => finding.ruleId === ruleId);
}

function analyzeInTempProject(
  context: test.TestContext,
  files: FileMap,
  entry = 'src/hierarchy/resolve.ts',
): Finding[] {
  const root = tempProject(context, files);
  const file = path.join(root, entry);
  const program = ts.createProgram([file], {
    target: ts.ScriptTarget.ES2022,
    module: ts.ModuleKind.NodeNext,
    moduleResolution: ts.ModuleResolutionKind.NodeNext,
    strict: true,
    types: [],
  });
  const parsed = program.getSourceFile(file);
  assert.ok(parsed);
  return analyzeFile(program, parsed);
}

function payloadPackageFiles(packageName: string): FileMap {
  return {
    'package.json': JSON.stringify({ name: packageName }),
    'src/database/types.ts': `
      export type FindOne = (args: { collection: string; where: object }) => Promise<object | null>;
      export type Find = (args: { collection: string; where?: object }) => Promise<{ docs: object[] }>;
      export type Connect = () => Promise<void>;
      export interface BaseDatabaseAdapter {
        findOne: FindOne;
        find: Find;
        connect?: Connect;
      }
    `,
    'src/collections/operations/findByID.ts': `
      import type { BasePayload } from '../../index.js';
      export async function findByIDOperation(args: { id: string; collection: string; payload: BasePayload }) {
        const { payload, collection, id } = args;
        if (collection === 'skip') return null;
        if (!id) return null;
        const doc = await payload.db.findOne({ collection, where: { id } });
        if (!doc) return null;
        return doc;
      }
    `,
    'src/collections/operations/local/findByID.ts': `
      import type { BasePayload } from '../../../index.js';
      import { findByIDOperation } from '../findByID.js';
      export async function findByIDLocal(payload: BasePayload, options: { id: string; collection: string }) {
        return findByIDOperation({ ...options, payload });
      }
    `,
    'src/index.ts': `
      import type { BaseDatabaseAdapter } from './database/types.js';
      import { findByIDLocal } from './collections/operations/local/findByID.js';
      export class BasePayload {
        db!: BaseDatabaseAdapter;
        findByID = async (options: { id: string; collection: string }) => {
          return findByIDLocal(this, options);
        };
        find = async (options: { collection: string; where?: object }) => {
          return this.db.find(options);
        };
        connect = async () => {
          return this.db.connect?.();
        };
      }
    `,
  };
}

test('service-query-in-loop: Payload Local API findByID -> BaseDatabaseAdapter.findOne is detected in payload source', (context) => {
  const source = `
    import type { BasePayload } from '../index.js';
    export async function validateHierarchy(payload: BasePayload, ids: string[]) {
      for (const id of ids) {
        await payload.findByID({ id, collection: 'pages' });
        await payload.findByID({ id, collection: 'skip' });
      }
    }
  `;
  const findings = rule(
    analyzeInTempProject(context, { ...payloadPackageFiles('payload'), 'src/hierarchy/resolve.ts': source }),
    'service-query-in-loop',
  );
  assert.equal(findings.length, 2);
  for (const finding of findings) {
    assert.match(finding.message, /can run.*db\.findOne/);
    assert.match(finding.contextualReason ?? '', /deeper than the callee/);
    assert.doesNotMatch(finding.message, /round trips?/);
  }
  const migration = 'src/predefinedMigrations/v2-v3/resolve.ts';
  const migrationFindings = rule(
    analyzeInTempProject(
      context,
      { ...payloadPackageFiles('payload'), [migration]: source.replace('../index.js', '../../index.js') },
      migration,
    ),
    'service-query-in-loop',
  );
  assert.equal(migrationFindings.length, 2);
  for (const finding of migrationFindings) {
    assert.match(finding.message, /Review which inputs reach the database/);
    assert.match(finding.contextualReason ?? '', /in operator tooling/);
  }
});

test('service-query-in-loop: Payload connect() and chunked find() stay quiet, and non-payload BaseDatabaseAdapter stays quiet', (context) => {
  const source = `
    import type { BasePayload } from '../index.js';
    export async function run(payload: BasePayload, ids: string[], chunks: string[][]) {
      for (const _id of ids) {
        await payload.connect();
      }
      for (const chunk of chunks) {
        await payload.find({ collection: 'pages', where: { id: { in: chunk } } });
      }
    }
  `;
  assert.equal(
    rule(
      analyzeInTempProject(context, { ...payloadPackageFiles('payload'), 'src/hierarchy/resolve.ts': source }),
      'service-query-in-loop',
    ).length,
    0,
  );

  const nonPayloadSource = `
    import type { BasePayload } from '../index.js';
    export async function validateHierarchy(payload: BasePayload, ids: string[]) {
      for (const id of ids) {
        await payload.findByID({ id, collection: 'pages' });
      }
    }
  `;
  assert.equal(
    rule(
      analyzeInTempProject(context, {
        ...payloadPackageFiles('other-app'),
        'src/hierarchy/resolve.ts': nonPayloadSource,
      }),
      'service-query-in-loop',
    ).length,
    0,
  );
});

test('orm-query-in-loop: MikroORM SqlEntityManager via getActiveManager<SqlEntityManager> is detected when types are missing', () => {
  const source = `
    import { SqlEntityManager } from '@medusajs/framework/mikro-orm/postgresql';
    class BaseRepo {
      getActiveManager<T>(_ctx: object): T { return {} as T; }
    }
    export class CategoryRepo extends BaseRepo {
      async softDelete(ids: string[], chunks: string[][], ctx: object) {
        const manager = super.getActiveManager<SqlEntityManager>(ctx);
        await Promise.all(ids.map(async (id) => manager.findOne('ProductCategory', { id })));
        for (const chunk of chunks) await manager.find('ProductCategory', { id: chunk });
        for (const id of ids) manager.getReference('ProductCategory', id);
      }
    }
  `;
  const findings = rule(lint(source), 'orm-query-in-loop');
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 9);
  assert.match(findings[0].message, /^MikroORM\.findOne\(\)/);
});

test('service-query-in-loop: helper wrapping untyped MikroORM EntityManager is detected, unrelated SqlEntityManager stays quiet', () => {
  const helperFiles = (pkg: string): FileMap => ({
    'categories.ts': `
      import { SqlEntityManager } from '${pkg}';
      export class Categories {
        constructor(private manager: SqlEntityManager) {}
        async load(id: string) { return this.manager.findOne('ProductCategory', { id }); }
        reference(id: string) { return this.manager.getReference('ProductCategory', id); }
      }
    `,
  });
  const caller = (method: string) => `
    import { Categories } from './categories.js';
    export async function run(categories: Categories, ids: string[]) {
      for (const id of ids) await categories.${method}(id);
    }
  `;
  assert.equal(rule(lint(caller('load'), helperFiles('@mikro-orm/postgresql')), 'service-query-in-loop').length, 1);
  assert.equal(
    rule(lint(caller('reference'), helperFiles('@mikro-orm/postgresql')), 'service-query-in-loop').length,
    0,
  );
  assert.equal(rule(lint(caller('load'), helperFiles('@acme/in-memory')), 'service-query-in-loop').length, 0);
});

test('orm-query-in-loop: MikroORM managers through namespace imports, local aliases and source stubs are detected', () => {
  const loop = (receiver: string) => `
      await Promise.all(ids.map(async (id) => ${receiver}.findOne('ProductCategory', { id })));`;
  const namespaced = `
    import * as Mikro from '@mikro-orm/core';
    export async function run(manager: Mikro.EntityManager, ids: string[]) {${loop('manager')}
    }
  `;
  const aliased = `
    import { SqlEntityManager } from '@mikro-orm/postgresql';
    type Manager = SqlEntityManager;
    export async function run(manager: Manager, ids: string[]) {${loop('manager')}
    }
  `;
  const stubbed = `
    /// <reference path="./mikro-orm.d.ts" />
    import { EntityManager } from '@mikro-orm/core';
    export async function run(manager: EntityManager, ids: string[]) {${loop('manager')}
    }
  `;
  const stub = {
    'mikro-orm.d.ts': `
      declare module '@mikro-orm/core' {
        export class EntityManager { findOne(entity: string, where: object): Promise<object | null>; }
      }
    `,
  };
  for (const source of [namespaced, aliased]) assert.equal(rule(lint(source), 'orm-query-in-loop').length, 1);
  assert.equal(rule(lint(stubbed, stub), 'orm-query-in-loop').length, 1);
});

test('service-query-in-loop: a source-stubbed MikroORM manager inside a helper is detected', () => {
  const files: FileMap = {
    'mikro-orm.d.ts': `
      declare module '@mikro-orm/core' {
        export class EntityManager { findOne(entity: string, where: object): Promise<object | null>; }
      }
    `,
    'categories.ts': `
      /// <reference path="./mikro-orm.d.ts" />
      import { EntityManager } from '@mikro-orm/core';
      export class Categories {
        constructor(private manager: EntityManager) {}
        async load(id: string) { return this.manager.findOne('ProductCategory', { id }); }
      }
    `,
  };
  const caller = `
    import { Categories } from './categories.js';
    export async function run(categories: Categories, ids: string[]) {
      for (const id of ids) await categories.load(id);
    }
  `;
  assert.equal(rule(lint(caller, files), 'service-query-in-loop').length, 1);
});

test('orm-query-in-loop: a generic factory whose return type is not its MikroORM type argument stays quiet', () => {
  const source = `
    import { EntityManager } from '@mikro-orm/core';
    interface Registry<T> { findOne(entity: string, where: object): Promise<T | undefined>; }
    function createRegistry<T>(): Registry<T> { return { findOne: async () => undefined }; }
    export async function run(ids: string[]) {
      const registry = createRegistry<EntityManager>();
      await Promise.all(ids.map(async (id) => registry.findOne('ProductCategory', { id })));
    }
  `;
  assert.equal(rule(lint(source), 'orm-query-in-loop').length, 0);
  const untyped = source.replace('createRegistry<T>(): Registry<T>', 'createRegistry<T>(): any');
  assert.equal(rule(lint(untyped), 'orm-query-in-loop').length, 0);
});
