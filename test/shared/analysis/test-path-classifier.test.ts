import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import ts from 'typescript';
import { createFileContext } from '../../../lib/security/file-context.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import literalAwaitFixes from '../../../lib/performance/site-fixes/literal-awaits.js';
import type { Finding } from '../../../lib/shared/types.js';
import { isTestSource } from '../../../lib/performance/analysis/review-context.js';
import { classifyExecutionContext } from '../../../lib/shared/analysis/execution-context.js';
import { testPathKind, testPathKindInProject } from '../../../lib/shared/test-paths.js';
import os from 'node:os';

function tempProject(context: TestContext, files: Record<string, string>): string {
  const parent = process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, 'Temp', 'AI-Work') : os.tmpdir();
  fs.mkdirSync(parent, { recursive: true });
  const root = fs.mkdtempSync(path.join(parent, 'loadwise-test-path-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true, maxRetries: 5 }));
  for (const [file, contents] of Object.entries(files)) {
    const target = path.join(root, file);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, contents);
  }
  return root;
}

test('test path kinds distinguish test cases, support files and production paths', () => {
  const paths = {
    'src/latest/a.ts': undefined,
    'src/contest/a.ts': undefined,
    'src/attest/a.ts': undefined,
    'src/latest-utils/a.ts': undefined,
    'src/retrieval/a.ts': undefined,
    'src/testing/a.ts': undefined,
    'spec/a.ts': 'test-directory',
    'specs/a.ts': 'test-directory',
    'src/__tests__/a.ts': 'test-directory',
    'src\\__tests__\\a.ts': 'test-directory',
    'test/a.ts': 'test-directory',
    'tests/a.ts': 'test-directory',
    'integration-tests/a.ts': 'test-directory',
    'test-d/foo.ts': 'test-directory',
    'type-tests/foo.ts': 'test-directory',
    'dtslint/foo.ts': 'test-directory',
    'src/a.test.ts': 'test-file',
    'src/a.test-d.ts': 'test-file',
    'src/a.spec.ts': 'test-file',
    'a.e2e-spec.ts': 'e2e',
    'a.e2e-test.ts': 'e2e',
    'a.cy.ts': 'e2e',
    'cypress/component/a.tsx': 'e2e',
    'e2e/a.ts': 'e2e',
    'a.stories.tsx': undefined,
    'test-utils/a.ts': 'helper',
    'medusa-test-utils/a.ts': 'helper',
    'agent-evals/a.ts': 'helper',
    'src/testSetup.ts': 'helper',
    'jest.setup.ts': 'helper',
    'playwright.config.ts': 'helper',
    'playwright-ct.config.ts': 'helper',
    'playwright.setup.ts': 'helper',
    'src/playwright-browser-pool.ts': undefined,
    'fixtures/a.ts': 'fixture',
    'test/__fixtures__/a.test.ts': 'fixture',
    'src/__mocks__/a.ts': 'fixture',
  };

  assert.deepEqual(Object.fromEntries(Object.keys(paths).map((file) => [file, testPathKind(file)])), paths);
});

test('absolute paths classify inside their own project', (context) => {
  const root = tempProject(context, { 'tests/standalone/package.json': '{"private":true}' });
  assert.equal(testPathKindInProject(path.join(root, 'tests/standalone/src/server.ts')), undefined);
  assert.equal(testPathKindInProject(path.join(root, 'tests/standalone/test/server.ts')), 'test-directory');
});

test('a nested TypeScript-only config keeps the source path inside its owning package', (context) => {
  const root = tempProject(context, {
    'packages/service/package.json': '{"private":true}',
    'packages/service/src/__tests__/resources/case/tsconfig.json': '{}',
  });
  const file = path.join(root, 'packages/service/src/__tests__/resources/case/fixture.ts');
  assert.equal(testPathKindInProject(file), 'test-directory');
});

for (const folder of ['test', 'tests', 'spec', 'e2e']) {
  test(`a TypeScript-only config below ${folder} keeps the outer test ownership`, (context) => {
    const root = tempProject(context, {
      'package.json': '{"private":true}',
      [`${folder}/integration/tsconfig.json`]: '{}',
    });
    const kind = folder === 'e2e' ? 'e2e' : 'test-directory';
    assert.equal(testPathKindInProject(path.join(root, folder, 'integration/case.ts')), kind);
  });
}

test('a markerless fixture file keeps its literal awaits serial', (context) => {
  const text = 'export async function load() { return [await loadFirst(), await loadSecond()]; }';
  const root = tempProject(context, {});
  const fixFor = (file: string) => {
    const sourceFile = ts.createSourceFile(path.join(root, file), text, ts.ScriptTarget.Latest, true);
    let node: ts.Node | undefined;
    (function find(current: ts.Node): void {
      if (ts.isCallExpression(current)) node ??= current;
      ts.forEachChild(current, find);
    })(sourceFile);
    const finding: Finding = { id: 'serial', ruleId: 'serial-awaits-in-literal', file, line: 1, message: '' };
    return literalAwaitFixes['serial-awaits-in-literal']({ finding, node, sourceFile, load: () => null });
  };

  assert.ok(fixFor('src/data.ts'));
  assert.equal(fixFor('fixtures/data.ts'), undefined);
});

test('a standalone TypeScript config prevents ambient helper folders from setting test context', (context) => {
  const root = tempProject(context, {
    'package.json': '{"private":true}',
    'sandbox/api/tsconfig.json': '{"include":["src"]}',
  });
  const file = path.join(root, 'sandbox/api/src/server.ts');
  const source = ts.createSourceFile(file, "import fs from 'node:fs';", ts.ScriptTarget.Latest, true);
  assert.equal(testPathKindInProject(file), undefined);
  assert.equal(isTestSource(file), false);
  assert.equal(createFileContext(source).isTestSource, false);
  assert.equal(classifyExecutionContext(source).runtime, 'node-server');
});

test('only explicit specs or Cypress test evidence changes security context', (context) => {
  const root = tempProject(context, { 'package.json': '{"private":true}' });
  const isSecurityTest = (file: string) =>
    createFileContext(ts.createSourceFile(path.join(root, file), 'export {};', ts.ScriptTarget.Latest, true))
      .isTestSource;

  for (const file of ['src/specs/server.ts', 'src/cypress/server.ts']) assert.equal(isSecurityTest(file), false, file);
  for (const file of ['src/specs/server.spec.ts', 'src/cypress/server.cy.ts', 'cypress/support/index.ts']) {
    assert.equal(isSecurityTest(file), true, file);
  }
});

test('declared workspaces retain their quality helper paths across nested package boundaries', (context) => {
  const root = tempProject(context, {
    'package.json': '{"private":true}',
    'pnpm-workspace.yaml': "packages:\n  - packages/quality/**\n  - '!packages/quality/testing/local'\n",
    'packages/quality/environments/containers/package.json': '{"name":"containers"}',
    'packages/quality/testing/package.json': '{"name":"intermediate-package"}',
    'packages/quality/testing/runner/src/nested/tsconfig.json': '{}',
    'packages/quality/testing/runner/package.json': '{"name":"runner"}',
    'packages/quality/testing/local/package.json': '{"name":"local"}',
    'packages/quality/environments/external/package.json': '{"name":"external"}',
    'packages/quality/environments/external/.git': 'gitdir: elsewhere\n',
    'packages/quality/environments/external/nested/package.json': '{"name":"nested"}',
    'packages/quality/production/containers/package.json': '{"name":"app-containers"}',
  });
  const classify = (file: string) => testPathKindInProject(path.join(root, file));
  assert.equal(classify('packages/quality/environments/containers/src/tracing.ts'), 'helper');
  assert.equal(classify('packages/quality/testing/runner/src/run.ts'), 'helper');
  assert.equal(classify('packages/quality/testing/runner/src/nested/run.ts'), 'helper');
  assert.equal(classify('packages/quality/testing/local/src/service.ts'), undefined);
  assert.equal(classify('packages/quality/environments/external/src/service.ts'), undefined);
  assert.equal(classify('packages/quality/environments/external/nested/src/service.ts'), undefined);
  assert.equal(classify('packages/quality/production/containers/src/service.ts'), undefined);
});

test('nested configs retain context in declared helper packages', (context) => {
  const helper = 'packages/test-utils';
  const excluded = 'local/test-utils';
  const root = tempProject(context, {
    'package.json': '{"workspaces":["packages/*"]}',
    [helper + '/package.json']: '{"name":"test-utils"}',
    [helper + '/src/nested/tsconfig.json']: '{}',
    [excluded + '/package.json']: '{"name":"local-test-utils"}',
    [excluded + '/src/nested/tsconfig.json']: '{}',
  });
  const classify = (folder: string) => testPathKindInProject(path.join(root, folder, 'src/nested/worker.ts'));
  assert.equal(classify(helper), 'helper');
  assert.equal(classify(excluded), undefined);
});

test('lookalike standalone packages keep their own source paths', (context) => {
  const root = tempProject(context, {
    'package.json': '{"private":true,"workspaces":["packages/*"]}',
    'quality/environments/package.json': '{"name":"production-environments"}',
    'quality/environments/containers/package.json': '{"name":"production-containers"}',
  });
  for (const file of ['quality/environments/src/server.ts', 'quality/environments/containers/src/server.ts']) {
    assert.equal(testPathKindInProject(path.join(root, file)), undefined);
  }
});

test('ordinary sources beneath undeclared quality folders retain their server runtime', (context) => {
  const root = tempProject(context, { 'package.json': '{"name":"production"}' });
  for (const folder of ['quality/testing', 'quality/environments']) {
    const filename = path.join(root, folder, 'src/server.ts');
    const source = ts.createSourceFile(filename, "import fs from 'node:fs';", ts.ScriptTarget.Latest, true);
    assert.equal(testPathKindInProject(filename), undefined, folder);
    assert.equal(classifyExecutionContext(source).runtime, 'node-server', folder);
  }
});

test('workspace declarations refresh test paths and reused SourceFiles between analysis batches', async (context) => {
  const declared = 'packages:\n  - packages/quality/**\n';
  const packageFolder = 'packages/quality/environments/containers';
  const root = tempProject(context, {
    'pnpm-workspace.yaml': declared,
    [`${packageFolder}/package.json`]: '{"name":"containers"}',
  });
  const declaration = path.join(root, 'pnpm-workspace.yaml');
  const file = path.join(root, packageFolder, 'src/tracing.ts');
  const source = ts.createSourceFile(file, "import fs from 'node:fs';", ts.ScriptTarget.Latest, true);
  const reads = context.mock.method(fs, 'readFileSync');
  const assertContext = (isTest: boolean, batches: number) => {
    assert.equal(testPathKindInProject(file), isTest ? 'helper' : undefined);
    assert.equal(isTestSource(file), isTest);
    assert.equal(classifyExecutionContext(source).runtime, isTest ? 'test-fixture' : 'node-server');
    assert.equal(reads.mock.calls.filter((call) => call.arguments[0] === declaration).length, batches);
  };

  assertContext(true, 1);
  await Promise.resolve();
  fs.writeFileSync(declaration, `${declared}  - '!${packageFolder}'\n`);
  assertContext(false, 2);
  await Promise.resolve();
  fs.writeFileSync(declaration, declared);
  assertContext(true, 3);
});

test('HTTP timeout findings refresh when a reused source joins or leaves a quality workspace', async (context) => {
  const packageFolder = 'packages/quality/testing/runner';
  const sourceName = packageFolder + '/src/request.ts';
  const include = 'packages:\n  - packages/quality/**\n';
  const exclude = include + "  - '!" + packageFolder + "'\n";
  const root = tempProject(context, {
    'pnpm-workspace.yaml': exclude,
    [packageFolder + '/package.json']: '{"name":"runner"}',
    [sourceName]: "export async function run() { await fetch('https://example.test'); }",
  });
  const filename = path.join(root, sourceName);
  const program = ts.createProgram([filename], { types: [] });
  const source = program.getSourceFile(filename);
  assert.ok(source);
  const timeoutCount = () =>
    analyzeFile(program, source).filter(({ ruleId }) => ruleId === 'http-call-without-timeout').length;

  assert.equal(timeoutCount(), 1);
  await Promise.resolve();
  fs.writeFileSync(path.join(root, 'pnpm-workspace.yaml'), include);
  assert.equal(timeoutCount(), 0);
  await Promise.resolve();
  fs.writeFileSync(path.join(root, 'pnpm-workspace.yaml'), exclude);
  assert.equal(timeoutCount(), 1);
});

test('a nested config inside a test directory keeps its test ownership', (context) => {
  const root = tempProject(context, {
    'package.json': '{"private":true}',
    'tests/unit/tsconfig.json': '{}',
  });
  assert.equal(testPathKindInProject(path.join(root, 'tests/unit/case.ts')), 'test-directory');
});
