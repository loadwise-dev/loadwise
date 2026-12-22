import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { schemaInventory, useSnapshot } from '../../lib/performance/schema/context.js';
import { findProjectRoot } from '../../lib/shared/nearest-project-root.js';
import { loadPrismaSchema } from '../../lib/performance/schema/prisma-schema.js';
import { migrationIndexes, projectRootOf } from '../../lib/performance/schema/project-indexes.js';
import { withSourceScanInventories } from '../../lib/performance/scan-inventories.js';

test('immediate refreshes see new project roots, Prisma schemas and migration indexes after a failed scan', (context) => {
  const root = tempDirectory(context, 'schema-refresh-');
  const nested = path.join(root, 'src');
  const source = path.join(nested, 'index.ts');
  fs.mkdirSync(nested);
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  assert.throws(
    () =>
      withSourceScanInventories(() => {
        assert.equal(projectRootOf(source), root);
        assert.equal(loadPrismaSchema(root), undefined);
        const indexes = migrationIndexes(root);
        assert.strictEqual(migrationIndexes(root), indexes);
        assert.equal(indexes.size, 0);
        throw new Error('interrupted scan');
      }),
    /interrupted scan/,
  );
  assert.equal(schemaInventory(), undefined);
  fs.writeFileSync(path.join(nested, 'package.json'), '{}');
  fs.writeFileSync(path.join(root, 'schema.prisma'), 'model User {\n  id Int @id\n}\n');
  fs.mkdirSync(path.join(root, 'migrations'));
  fs.writeFileSync(path.join(root, 'migrations', 'init.sql'), 'CREATE INDEX users_email ON users (email);');
  withSourceScanInventories(() => {
    assert.equal(projectRootOf(source), nested);
    assert.equal(loadPrismaSchema(root)?.models.has('User'), true);
    assert.equal(migrationIndexes(root).get('users')?.indexes.length, 1);
  });
  assert.equal(schemaInventory(), undefined);
});

test('the project root is shared for the scan and looked up again for the next one', (context) => {
  const root = tempDirectory(context, 'project-root-cache-');
  const nested = path.join(root, 'src', 'deep');
  fs.mkdirSync(nested, { recursive: true });
  useSnapshot(undefined);
  assert.equal(findProjectRoot(nested), nested);
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  assert.equal(findProjectRoot(nested), nested, 'the earlier answer is reused during the scan');
  useSnapshot(undefined);
  assert.equal(findProjectRoot(nested), root);
  assert.equal(findProjectRoot(path.join(nested, 'file.ts')), root);
});

// A stray package.json one level above the project, such as one a mistaken `npm install` leaves in a
// parent folder, must not pull other projects on the disk into the scan.
function projectBelowStrayManifest(context: TestContext) {
  const outer = tempDirectory(context, 'project-root-boundary-');
  fs.writeFileSync(path.join(outer, 'package.json'), '{}');
  fs.mkdirSync(path.join(outer, 'other', 'migrations'), { recursive: true });
  fs.writeFileSync(path.join(outer, 'other', 'migrations', '001_init.sql'), 'CREATE INDEX a ON t (x);\n');
  const project = path.join(outer, 'proj');
  fs.mkdirSync(path.join(project, 'src'), { recursive: true });
  fs.writeFileSync(path.join(project, 'tsconfig.json'), '{}');
  fs.writeFileSync(path.join(project, 'src', 'a.ts'), 'export {};\n');
  return { outer, project };
}

test('the project root stops at the Git work tree instead of a package.json above it', (context) => {
  const { project } = projectBelowStrayManifest(context);
  fs.mkdirSync(path.join(project, '.git'));
  useSnapshot(undefined);
  assert.equal(findProjectRoot(path.join(project, 'src', 'a.ts')), project);
});

test('a package.json in the home folder never becomes the project root', (context) => {
  const { outer, project } = projectBelowStrayManifest(context);
  context.mock.method(os, 'homedir', () => outer);
  useSnapshot(undefined);
  assert.equal(findProjectRoot(project), project);
  useSnapshot(undefined);
});
