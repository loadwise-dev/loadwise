import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { siblingConfigs, withSiblingConfigInventory } from '../../../lib/shared/analysis/sibling-configs.js';
import { tempDirectory } from '../temp-project.js';

test('one scan keeps the inventories of distinct repositories with case-folded paths separate', (context) => {
  const directory = tempDirectory(context);
  // A Kelvin sign lowercases to k even on file systems that treat the original spellings as distinct.
  const repositories = [path.join(directory, 'project-k'), path.join(directory, 'project-\u212a')];
  fs.mkdirSync(repositories[0]);
  if (fs.existsSync(repositories[1])) return context.skip('file system already aliases these paths');
  fs.mkdirSync(repositories[1]);

  const siblingConfigsByRepo = repositories.map((repository, index) => {
    const siblingDirectory = path.join(repository, 'sibling');
    const siblingConfig = path.join(siblingDirectory, 'tsconfig.json');
    const callerName = index === 0 ? 'firstCaller' : 'secondCaller';
    fs.mkdirSync(path.join(repository, '.git'));
    fs.mkdirSync(siblingDirectory);
    fs.writeFileSync(siblingConfig, '{"files":["caller.ts"]}');
    fs.writeFileSync(path.join(siblingDirectory, 'caller.ts'), `${callerName}();\n`);
    const program = ts.createProgram([], { configFilePath: path.join(repository, 'tsconfig.json'), noLib: true });
    return { program, siblingConfig, callerName };
  });

  const platform = process.platform;
  // Exercise Windows path comparisons while keeping the host's real filesystem paths.
  Object.defineProperty(process, 'platform', { value: 'win32', configurable: true });
  try {
    withSiblingConfigInventory(() => {
      for (const { program, siblingConfig, callerName } of siblingConfigsByRepo) {
        const entries = siblingConfigs(program);
        assert.deepEqual(
          entries.map(({ configPath, files }) => [configPath, ...files.flatMap(({ names }) => [...names])]),
          [[siblingConfig, callerName]],
        );
      }
    });
  } finally {
    Object.defineProperty(process, 'platform', { value: platform, configurable: true });
  }
});
