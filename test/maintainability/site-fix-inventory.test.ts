import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { main } from '../../lib/maintainability/cli.js';
import { attachSiteFixes, createFileCache } from '../../lib/maintainability/cli/site-fix.js';
import { loadPolicy } from '../../lib/maintainability/project.js';
import { checkSizeLimits } from '../../lib/maintainability/quality/size-limits.js';
import { scanChangedFiles } from '../../lib/maintainability/scan-changed.js';
import { scan, scanSources } from '../../lib/maintainability/scan.js';
import type { PreviewInputs } from '../../lib/maintainability/types/scan-report.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { listFiles } from '../../lib/shared/system/project-files.js';
import { tempProject } from '../shared/temp-project.js';
import { parseReport } from '../types/cli-report.js';

const project = {
  'package.json': '{"private":true}',
  'src/render.ts': `export class Drawing {
  private line(left: number, top: number, right: number, bottom: number, width: number, scale: number) {
    return [left, top, right, bottom, width, scale];
  }
  render() { return this.line(1, 2, 3, 4, 5, 6); }
}`,
  'README.md': 'line',
};

test('private-method previews reuse the listing and still read declarations absent from the index', (context) => {
  const root = tempProject(context, project);
  const file = 'src/render.ts';
  const loaded = createFileCache(root)(file);
  assert.ok(loaded?.sourceFile);
  const [finding] = checkSizeLimits(loaded.sourceFile, file);
  function preview(projectFiles?: readonly string[]) {
    const candidate = { ...finding };
    attachSiteFixes([candidate], root, { projectFiles, identifierIndex: new Map() });
    return candidate.fix;
  }
  const files = listFiles(root);
  const read = fs.readdirSync;
  let listings = 0;
  context.mock.method(fs, 'readdirSync', (...args: Parameters<typeof read>) => {
    if (args[0] === root) listings++;
    return read(...args);
  });
  const reused = preview(files);
  assert.ok(reused);
  assert.equal(listings, 0);
  assert.deepEqual(preview(), reused);
  assert.equal(listings, 1);
  fs.writeFileSync(path.join(root, 'consumer.d.ts'), 'declare const line: string;');
  assert.equal(preview(listFiles(root)), undefined);
  assert.equal(preview(), undefined);
});

test('private-method previews use witnesses only for private packages and a complete inventory', (context) => {
  const root = tempProject(context, { ...project, 'consumer.d.ts': 'declare const color: string;' });
  const file = 'src/render.ts';
  const loaded = createFileCache(root)(file);
  assert.ok(loaded?.sourceFile);
  const [finding] = checkSizeLimits(loaded.sourceFile, file);
  function preview(inputs: PreviewInputs) {
    const candidate = { ...finding };
    attachSiteFixes([candidate], root, inputs);
    return candidate.fix;
  }
  const projectFiles = listFiles(root);
  const identifierWitnesses = new Map([['line', ['./src/render.ts']]]);
  const both = new Map([['line', [file, 'consumer.d.ts']]]);
  assert.ok(preview({ projectFiles, identifierWitnesses }));
  assert.equal(preview({ projectFiles, identifierWitnesses: both }), undefined);
  fs.writeFileSync(path.join(root, 'consumer.d.ts'), 'declare const line: string;');
  assert.equal(preview({ projectFiles, identifierWitnesses: new Map() }), undefined);
  assert.equal(preview({ identifierWitnesses }), undefined);
  fs.writeFileSync(path.join(root, 'consumer.d.ts'), 'declare const color: string;');
  fs.writeFileSync(path.join(root, 'package.json'), '{"private":false}');
  assert.equal(preview({ projectFiles, identifierWitnesses }), undefined);
});

const binary = packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
const skip = !process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(binary) && 'Go engine is not built';

function observeMaintRequests(context: TestContext) {
  const requests: { indexed: boolean; preview: boolean; witnesses: boolean }[] = [];
  const spawn = childProcess.spawnSync;
  const mock = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof spawn>) => {
    const result = spawn(...call);
    const input = call[2]?.input;
    if (call[1]?.[0] === 'scan' && typeof input === 'string') {
      const request: {
        scans?: { kind: string; payload: { options: { indexIdentifiers?: boolean; previewIdentifiers?: boolean } } }[];
      } = JSON.parse(input);
      const options = request.scans?.find(({ kind }) => kind === 'maint')?.payload.options;
      if (options) {
        requests.push({
          indexed: options.indexIdentifiers === true,
          preview: options.previewIdentifiers === true,
          witnesses: result.stdout.includes('"identifierWitnesses":'),
        });
      }
    }
    return result;
  });
  const session = process.env.LOADWISE_INTERNAL_ENGINE_SESSION;
  // One spawnSync call per request, which the mock reads.
  process.env.LOADWISE_INTERNAL_ENGINE_SESSION = '0';
  syncBuiltinESMExports();
  context.after(() => {
    mock.mock.restore();
    syncBuiltinESMExports();
    if (session === undefined) delete process.env.LOADWISE_INTERNAL_ENGINE_SESSION;
    else process.env.LOADWISE_INTERNAL_ENGINE_SESSION = session;
  });
  return requests;
}

test(
  'Go shares only complete, unfiltered listings with previews and omits them from reports',
  { skip },
  async (context) => {
    const original = process.env;
    context.after(() => {
      process.env = original;
    });
    process.env = { ...original, LOADWISE_ENGINE: 'go' };
    const requests = observeMaintRequests(context);
    const root = tempProject(context, { ...project, 'consumer.d.ts': 'declare const line: string;' });
    const policy = loadPolicy();
    const options = { indexIdentifiers: true };
    const full = await scan(root, policy, options);
    assert.deepEqual(full.projectFiles, listFiles(root));
    assert.ok(full.projectFiles?.includes('consumer.d.ts'));
    assert.ok(full.identifierIndex?.has('src/render.ts'));
    assert.ok(!Object.hasOwn(full, 'identifierWitnesses'));
    const fullRequest = { indexed: true, preview: false, witnesses: false };
    assert.deepEqual(requests.pop(), fullRequest);

    let output = '';
    context.mock.method(console, 'log', (message: string) => {
      output = message;
    });
    assert.equal(await main([root, '--engine', 'go', '--json', '--include-contextual']), 0);
    assert.deepEqual(requests.pop(), { indexed: true, preview: true, witnesses: true });
    const report = parseReport(output);
    assert.ok(!Object.hasOwn(report, 'projectFiles'));
    assert.ok(!Object.hasOwn(report, 'identifierIndex'));
    assert.ok(!Object.hasOwn(report, 'identifierWitnesses'));
    const method = report.findings.find((finding) => finding.ruleId === 'long-parameter-list');
    assert.ok(method);
    assert.equal(method.fix, undefined);

    assert.equal(await main([root, '--engine', 'go', '--json', '--fix-selection', 'all']), 0);
    assert.deepEqual(requests.pop(), fullRequest);
    assert.equal(await main([root, '--engine', 'go', '--json', '--fix', '--only', 'missing']), 2);
    assert.deepEqual(requests.pop(), fullRequest);

    const excluded = await scan(root, { ...policy, exclude: ['consumer.d.ts'] }, options);
    assert.equal(excluded.projectFiles, undefined);
    const ignored = await scan(root, { ...policy, isIgnored: (file) => file === 'consumer.d.ts' }, options);
    assert.equal(ignored.projectFiles, undefined);
    const scoped = await scan(root, policy, { ...options, inScope: (file) => file.startsWith('src/') });
    assert.equal(scoped.projectFiles, undefined);
    const changed = await scanChangedFiles(root, policy, ['src/render.ts'], { ...options, mayEnableRule: () => false });
    assert.equal(changed.projectFiles, undefined);
    assert.deepEqual(requests.pop(), fullRequest);
    fs.symlinkSync(path.join(root, 'src'), path.join(root, 'linked'), 'junction');
    const linked = await scan(root, policy, options);
    assert.deepEqual(linked.projectFiles, listFiles(root));
    assert.deepEqual(linked.projectFiles, full.projectFiles);
    assert.equal(await main([root, '--engine', 'go', '--json', '--include-contextual']), 0);
    assert.deepEqual(requests.pop(), { indexed: true, preview: true, witnesses: true });
    assert.deepEqual(parseReport(output), report);
  },
);

function fileLinkSkip(context: TestContext, create: () => void): boolean {
  try {
    create();
    return false;
  } catch (error) {
    if (!(error instanceof Error && 'code' in error && error.code === 'EPERM' && process.platform === 'win32'))
      throw error;
    context.skip('Creating a file symlink needs Windows developer mode or symlink privileges.');
    return true;
  }
}

const linkedProject = {
  ...project,
  'src/tint.ts': `export class Brush {
  private tint(red: number, green: number, blue: number, alpha: number, gamma: number, depth: number) {
    return [red, green, blue, alpha, gamma, depth];
  }
  paint() { return this.tint(1, 2, 3, 4, 5, 6); }
}`,
  'src/uses.ts': 'export const tint = 1;',
};

async function previewMatchesFullIndex(root: string) {
  const policy = loadPolicy();
  const full = await scan(root, policy, { indexIdentifiers: true });
  const preview = await scanSources(root, policy, { indexIdentifiers: true }, true);
  assert.ok(full.identifierIndex);
  assert.ok(preview.identifierWitnesses);
  assert.deepEqual(preview.projectFiles, listFiles(root));
  assert.deepEqual(preview.projectFiles, full.projectFiles);
  const listed = new Set(listFiles(root).map((file) => path.resolve(root, file)));
  for (const files of preview.identifierWitnesses.values())
    for (const file of files) assert.ok(listed.has(path.resolve(root, file)), file);
  const fixed = (inputs: PreviewInputs) => {
    const findings = structuredClone(full.findings);
    attachSiteFixes(findings, root, inputs);
    return JSON.stringify(findings.map(({ ruleId, file, line, fix }) => ({ ruleId, file, line, fix })));
  };
  const fromIndex = fixed({ identifierIndex: full.identifierIndex, projectFiles: full.projectFiles });
  const fromPreview = fixed({ identifierWitnesses: preview.identifierWitnesses, projectFiles: preview.projectFiles });
  assert.equal(fromPreview, fromIndex);
  const methods = JSON.parse(fromIndex).filter(({ ruleId }: { ruleId: string }) => ruleId === 'long-parameter-list');
  assert.deepEqual(
    methods.map(({ file, fix }: { file: string; fix?: unknown }) => [file, fix !== undefined]),
    [
      ['src/render.ts', true],
      ['src/tint.ts', false],
    ],
  );
}

const linkVariants: [string, (root: string, outside: string) => void][] = [
  ['a junction outside the root', (root, outside) => fs.symlinkSync(outside, path.join(root, 'outside'), 'junction')],
  ['a dangling junction', (root) => fs.symlinkSync(path.join(root, 'gone'), path.join(root, 'dangling'), 'junction')],
  [
    'a file link outside the root',
    (root, outside) => fs.symlinkSync(path.join(outside, 'shared.ts'), path.join(root, 'src', 'shared.ts'), 'file'),
  ],
];

for (const [variant, create] of linkVariants) {
  test(`Go previews with ${variant} match the full index and the unlinked report`, { skip }, async (context) => {
    const original = process.env;
    context.after(() => {
      process.env = original;
    });
    process.env = { ...original, LOADWISE_ENGINE: 'go' };
    const requests = observeMaintRequests(context);
    const root = tempProject(context, linkedProject);
    const outside = tempProject(context, { 'shared.ts': 'export const line = 1; export const tint = 2;' });
    let output = '';
    context.mock.method(console, 'log', (message: string) => {
      output = message;
    });
    const run = async () => {
      assert.equal(await main([root, '--engine', 'go', '--json', '--include-contextual']), 0);
      assert.deepEqual(requests.pop(), { indexed: true, preview: true, witnesses: true });
      return output;
    };
    await previewMatchesFullIndex(root);
    const baseline = await run();
    if (fileLinkSkip(context, () => create(root, outside))) return;
    await previewMatchesFullIndex(root);
    assert.equal(await run(), baseline);
  });
}

test('Go refuses previews when a link accompanies an unreadable entry', { skip }, async (context) => {
  const original = process.env;
  context.after(() => {
    process.env = original;
  });
  process.env = { ...original, LOADWISE_ENGINE: 'go' };
  const root = tempProject(context, { ...project, 'blocked/consumer.js': 'export const line = 1;' });
  fs.symlinkSync(path.join(root, 'src'), path.join(root, 'linked'), 'junction');
  const blocked = path.join(root, 'blocked');
  const read = fs.readdirSync;
  context.mock.method(fs, 'readdirSync', (...args: Parameters<typeof read>) => {
    if (args[0] === blocked) throw Object.assign(new Error('listing denied'), { code: 'EACCES' });
    return read(...args);
  });
  context.mock.method(console, 'error', () => {});
  const preview = await scanSources(root, loadPolicy(), { indexIdentifiers: true }, true);
  assert.equal(preview.projectFiles, undefined);
  assert.equal(preview.identifierWitnesses, undefined);
  const requests = observeMaintRequests(context);
  context.mock.method(console, 'log', () => {});
  await main([root, '--engine', 'go', '--json']);
  assert.deepEqual(requests.pop(), { indexed: true, preview: false, witnesses: false });
});

test('Go refuses to share an incomplete listing after a directory skip', { skip }, async (context) => {
  const original = process.env;
  context.after(() => {
    process.env = original;
  });
  process.env = { ...original, LOADWISE_ENGINE: 'go' };
  const root = tempProject(context, { ...project, 'blocked/consumer.js': 'export const line = 1;' });
  const blocked = path.join(root, 'blocked');
  const read = fs.readdirSync;
  context.mock.method(fs, 'readdirSync', (...args: Parameters<typeof read>) => {
    if (args[0] === blocked) throw Object.assign(new Error('listing denied'), { code: 'EACCES' });
    return read(...args);
  });
  context.mock.method(console, 'error', () => {});
  const result = await scan(root, loadPolicy(), { indexIdentifiers: true });
  assert.ok(result.skippedFiles?.some(({ file }) => file === blocked));
  assert.equal(result.projectFiles, undefined);
  const requests = observeMaintRequests(context);
  context.mock.method(console, 'log', () => {});
  await main([root, '--engine', 'go', '--json']);
  assert.deepEqual(requests.pop(), { indexed: true, preview: false, witnesses: false });
});
