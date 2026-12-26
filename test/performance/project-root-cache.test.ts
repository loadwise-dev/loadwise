import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { findProjectRoot } from '../../lib/shared/nearest-project-root.js';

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

// Runs first: the home folder is read once per process.
test('a package.json in the home folder never becomes the project root', (context) => {
  const { outer, project } = projectBelowStrayManifest(context);
  context.mock.method(os, 'homedir', () => outer);
  assert.equal(findProjectRoot(project), project);
});

test('the project root stops at the Git work tree instead of a package.json above it', (context) => {
  const { project } = projectBelowStrayManifest(context);
  fs.mkdirSync(path.join(project, '.git'));
  assert.equal(findProjectRoot(path.join(project, 'src', 'a.ts')), project);
});
