import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../shared/temp-project.js';
import { scan } from '../../lib/maintainability/scan.js';
import { defaultLimits } from '../../lib/maintainability/quality/limits.js';
import type { MaintainabilityPolicy } from '../../lib/maintainability/types/policy.js';

const branchyFunction = (name: string) =>
  `export function ${name}(value: number): number {\n  if (value > 1) { return 1; }\n  if (value > 2) { return 2; }\n  if (value > 3) { return 3; }\n  return 0;\n}\n`;
const policyWith = (maxComplexity: number): MaintainabilityPolicy => ({
  exclude: [],
  boundaries: [],
  placement: [],
  limits: defaultLimits,
  limitsFor: () => ({ ...defaultLimits, maxComplexity }),
});

interface CacheProject {
  root: string;
  storeFolder: string;
  write(name: string, text: string): void;
}

// Runs `body` with a project and a private cache root, restoring the environment afterwards.
async function withProject(body: (project: CacheProject) => Promise<void>): Promise<void> {
  const root = createTempDirectory('maint-facts-');
  const cacheRoot = createTempDirectory('maint-facts-store-');
  const previous = { root: process.env.LOADWISE_SCAN_CACHE_ROOT, off: process.env.LOADWISE_NO_CACHE };
  process.env.LOADWISE_SCAN_CACHE_ROOT = cacheRoot;
  delete process.env.LOADWISE_NO_CACHE;
  const write = (name: string, text: string) => fs.writeFileSync(path.join(root, name), text);
  write('package.json', '{ "private": true }\n');
  try {
    await body({ root, storeFolder: path.join(cacheRoot, 'maint-file-facts'), write });
  } finally {
    const restored: [string, string | undefined][] = [
      ['LOADWISE_SCAN_CACHE_ROOT', previous.root],
      ['LOADWISE_NO_CACHE', previous.off],
    ];
    for (const [name, value] of restored) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
    removeTempDirectory(root);
    removeTempDirectory(cacheRoot);
  }
}

const findingsOf = async (root: string, policy = policyWith(2)) => JSON.stringify((await scan(root, policy)).findings);
const uncachedFindings = async (root: string, policy = policyWith(2)) => {
  process.env.LOADWISE_NO_CACHE = '1';
  try {
    return await findingsOf(root, policy);
  } finally {
    delete process.env.LOADWISE_NO_CACHE;
  }
};

test('cold, warm and disabled facts caches report the same findings', async () => {
  await withProject(async ({ root, storeFolder, write }) => {
    write('a.ts', branchyFunction('first'));
    write('b.ts', branchyFunction('second'));
    const cold = await findingsOf(root);
    assert.equal(fs.readdirSync(storeFolder).filter((name) => name.endsWith('.v8')).length, 1);
    assert.match(cold, /complexity/i);
    assert.equal(await findingsOf(root), cold);
    assert.equal(await uncachedFindings(root), cold);
  });
});

test('editing one file reanalyses it and still matches an uncached scan', async () => {
  await withProject(async ({ root, write }) => {
    write('a.ts', branchyFunction('first'));
    write('b.ts', branchyFunction('second'));
    await findingsOf(root);
    write('b.ts', 'export const second = 1;\n');
    const edited = await findingsOf(root);
    assert.equal(edited, await uncachedFindings(root));
    assert.doesNotMatch(edited, /second/);
  });
});

test('a changed limit invalidates the stored facts of every file', async () => {
  await withProject(async ({ root, write }) => {
    write('a.ts', branchyFunction('first'));
    const strict = await findingsOf(root, policyWith(2));
    const relaxed = await findingsOf(root, policyWith(50));
    assert.notEqual(relaxed, strict);
    assert.equal(relaxed, await uncachedFindings(root, policyWith(50)));
    assert.equal(await findingsOf(root, policyWith(2)), strict);
  });
});

test('a changed package manifest invalidates the stored facts', async () => {
  await withProject(async ({ root, write }) => {
    write('a.ts', branchyFunction('first'));
    await findingsOf(root);
    write('package.json', '{ "private": true, "name": "renamed" }\n');
    assert.equal(await findingsOf(root), await uncachedFindings(root));
  });
});

test('LOADWISE_NO_CACHE=1 writes no facts store', async () => {
  await withProject(async ({ root, storeFolder, write }) => {
    write('a.ts', branchyFunction('first'));
    await uncachedFindings(root);
    assert.equal(fs.existsSync(storeFolder), false);
  });
});

test('a corrupt facts store is ignored and replaced', async () => {
  await withProject(async ({ root, storeFolder, write }) => {
    write('a.ts', branchyFunction('first'));
    const expected = await findingsOf(root);
    const [store] = fs.readdirSync(storeFolder);
    fs.writeFileSync(path.join(storeFolder, store), 'not a store');
    assert.equal(await findingsOf(root), expected);
    assert.notEqual(fs.readFileSync(path.join(storeFolder, store), 'utf8'), 'not a store');
  });
});
