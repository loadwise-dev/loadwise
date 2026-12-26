import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import type { TestContext } from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { locations, scanDirectory } from '../cli/scan-project.js';

const UNTRACKED_LOOP = '<li *ngFor="let item of items">{{ item }}</li>';
const rule = 'angular-ngfor-missing-trackby';

// `<temp>/outside/` sits beside the project `<temp>/app/`, whose package.json marks its root.
function createWorkspace(context: TestContext) {
  const workspace = tempDirectory(context, 'loadwise-template-url-');
  const outside = path.join(workspace, 'outside');
  const app = path.join(workspace, 'app');
  const files: Record<string, string> = {
    'outside/outside.html': UNTRACKED_LOOP,
    'app/package.json': '{ "name": "app" }',
    'app/tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', experimentalDecorators: true, types: [] },
      include: ['src/**/*.ts'],
    }),
    'app/node_modules/@angular/core/index.d.ts': 'export declare function Component(metadata: object): ClassDecorator;',
  };
  for (const [name, contents] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(workspace, name)), { recursive: true });
    fs.writeFileSync(path.join(workspace, name), contents);
  }
  fs.mkdirSync(path.join(app, 'src'), { recursive: true });
  return { app, outside };
}

function writeComponent(app: string, name: string, templateUrl: string) {
  fs.writeFileSync(
    path.join(app, 'src', `${name}.component.ts`),
    `import { Component } from '@angular/core';
@Component({ selector: 'x', templateUrl: ${JSON.stringify(templateUrl)} })
export class X {}`,
  );
}

function linkDirectory(context: TestContext, target: string, link: string): boolean {
  try {
    fs.symlinkSync(target, link, 'junction');
    return true;
  } catch {
    context.skip('this machine does not allow creating a directory link');
    return false;
  }
}

test('a templateUrl through a link is read only while it stays inside the project', (context) => {
  const { app, outside } = createWorkspace(context);
  const shared = path.join(app, 'shared');
  fs.mkdirSync(shared);
  fs.writeFileSync(path.join(shared, 'items.html'), UNTRACKED_LOOP);
  if (!linkDirectory(context, outside, path.join(app, 'src', 'leaving'))) return;
  if (!linkDirectory(context, shared, path.join(app, 'src', 'within'))) return;
  writeComponent(app, 'leaving', './leaving/outside.html');
  writeComponent(app, 'within', './within/items.html');
  const found = locations(scanDirectory(app), rule);
  assert.equal(found.length, 1, found.join(', '));
  assert.match(found[0], /within\.component\.ts|items\.html/);
});
