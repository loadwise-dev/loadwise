import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { isWorkspaceMember } from '../../lib/shared/workspaces.js';
import { tempProject } from '../shared/temp-project.js';

// editor/project-cli.js loads this function from the packaged server by path, and its own tests replace the module.
test('the editor may use a hoisted Loadwise only for a declared workspace member', (context) => {
  const root = tempProject(context, {
    'package.json': JSON.stringify({ workspaces: ['packages/*', '!packages/private'] }),
    'packages/app/package.json': '{"name":"app"}',
    'packages/private/package.json': '{"name":"private"}',
    'independent/package.json': '{"name":"independent"}',
  });
  const isMember = (folder: string) => isWorkspaceMember(root, path.join(root, folder));
  assert.equal(isMember('packages/app'), true);
  assert.equal(isMember('packages/private'), false);
  assert.equal(isMember('independent'), false);
});
