import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { repositoryPathFor } from '../../lib/shared/formats/finding-location.js';
import { tempProject } from './temp-project.js';

test('a report resolves each file it names once, however many findings point at it', (context) => {
  const repository = tempProject(context, { 'src/a.ts': '', 'src/b.ts': '' });
  fs.mkdirSync(path.join(repository, '.git'));
  const repositoryPath = repositoryPathFor(repository);
  const realpath = context.mock.method(fs.realpathSync, 'native');
  const findingsPerFile = 50;
  const names: string[] = [];
  for (let index = 0; index < findingsPerFile; index++) {
    names.push(repositoryPath('src/a.ts'), repositoryPath(path.join(repository, 'src', 'b.ts')));
  }
  assert.deepEqual(new Set(names), new Set(['src/a.ts', 'src/b.ts']));
  assert.equal(realpath.mock.callCount(), 2);
});
