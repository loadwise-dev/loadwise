import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import * as ts from 'typescript';
import { projectPrettier } from '../../../lib/shared/fix/fix-presentation.js';
import { leftoverTemporaryFiles, printRunNotes } from '../../../lib/shared/fix/fix-run-notes.js';
import { reversalProof, reverseTarget } from '../../../lib/shared/fix/fix-reversal-proof.js';
import { introducedTypeErrors } from '../../../lib/shared/fix/fix-typecheck.js';
import { tempProject } from '../temp-project.js';

function installPrettier(directory: string): void {
  const prettier = path.join(directory, 'node_modules', 'prettier');
  const loadwisePrettier = path.dirname(fileURLToPath(import.meta.resolve('prettier/package.json')));
  fs.mkdirSync(prettier, { recursive: true });
  fs.writeFileSync(path.join(prettier, 'package.json'), '{"name":"prettier","main":"index.js"}');
  fs.writeFileSync(path.join(prettier, 'index.js'), `module.exports = require(${JSON.stringify(loadwisePrettier)});`);
}

const tsconfig = '{ "compilerOptions": { "strict": true, "types": [], "noLib": true } }';

test('Prettier above the project root is not loaded, one inside it is', (context) => {
  const outer = tempProject(context, {});
  const project = path.join(outer, 'project');
  fs.mkdirSync(path.join(project, 'src'), { recursive: true });
  installPrettier(outer);
  assert.equal(projectPrettier(path.join(project, 'src'), project), undefined);
  installPrettier(project);
  assert.ok(projectPrettier(path.join(project, 'src'), project));
});

test('a project reached through a linked parent can load its own Prettier', (context) => {
  const outer = tempProject(context, { 'physical/project/package.json': '{}' });
  const alias = path.join(outer, 'alias');
  fs.symlinkSync(path.join(outer, 'physical'), alias, 'junction');
  const project = path.join(alias, 'project');
  installPrettier(project);
  assert.ok(projectPrettier(project, project));
  assert.ok(projectPrettier(fs.realpathSync.native(project), project));
});

test('a project cannot load a linked Prettier from outside its boundary', (context) => {
  const outer = tempProject(context, {});
  const project = path.join(outer, 'project');
  fs.mkdirSync(project);
  installPrettier(outer);
  fs.symlinkSync(path.join(outer, 'node_modules'), path.join(project, 'node_modules'), 'junction');
  assert.equal(projectPrettier(project, project), undefined);
});

test('a workspace member finds the Prettier at its Git repository root', (context) => {
  const repository = tempProject(context, { '.git/HEAD': 'ref: refs/heads/main\n' });
  const member = path.join(repository, 'packages', 'app');
  fs.mkdirSync(path.join(member, 'src'), { recursive: true });
  installPrettier(repository);
  assert.ok(projectPrettier(path.join(member, 'src'), member));
});

test('the type gate refuses removing an export another file imports and names the importer', (context) => {
  const reader = 'export const value = 1;\nexport const other = 2;\n';
  const route = "import { value } from './reader.js';\nexport const result: number = value;\n";
  const root = tempProject(context, { 'tsconfig.json': tsconfig, 'reader.ts': reader, 'route.ts': route });
  const readerPath = path.join(root, 'reader.ts');
  const routePath = path.join(root, 'route.ts');
  const originals = new Map([[readerPath, reader]]);

  const harmless = introducedTypeErrors(root, originals, new Map([[readerPath, 'export const value = 1;\n']]));
  assert.equal(harmless.size, 0);

  const refusals = introducedTypeErrors(root, originals, new Map([[readerPath, 'export const other = 2;\n']]));
  const reason = refusals.get(readerPath) ?? '';
  assert.match(reason, /TS(2305|2724)/);
  assert.ok(reason.includes(`importing file ${routePath}`) || reason.includes(path.basename(routePath)), reason);
});

test('the type gate refuses making an imported declaration private or renaming its export', (context) => {
  const reader = 'export const value = 1; export const other = value;';
  const root = tempProject(context, {
    'tsconfig.json': tsconfig,
    'reader.ts': reader,
    'route.ts': "import { value } from './reader.js'; export const result = value;",
  });
  const file = path.join(root, 'reader.ts');
  const refusal = (after: string) =>
    introducedTypeErrors(root, new Map([[file, reader]]), new Map([[file, after]])).get(file) ?? '';
  assert.match(refusal('const value = 1; export const other = value;'), /TS2459/);
  assert.match(refusal('const value = 1; const other = value;'), /TS2306/);
  assert.match(refusal('const value = 1; export { value as renamed };'), /TS2460/);
});

test('the type gate checks package imports without paths or baseUrl', (context) => {
  const reader = 'export const value = 1; export const other = 2;';
  const root = tempProject(context, {
    'tsconfig.json': '{"compilerOptions":{"module":"NodeNext","types":[],"noLib":true}}',
    'package.json': '{"imports":{"#internal":"./reader.js"}}',
    'reader.ts': reader,
    'route.ts': "import { value } from '#internal'; export const result = value;",
  });
  const file = path.join(root, 'reader.ts');
  const refusals = introducedTypeErrors(root, new Map([[file, reader]]), new Map([[file, 'export const other = 2;']]));
  assert.match(refusals.get(file) ?? '', /TS(2305|2724)/);
});

test('the type gate checks a package self-reference through NodeNext exports', (context) => {
  const reader = 'export const value = 1; export const other = 2;';
  const root = tempProject(context, {
    'tsconfig.json': '{"compilerOptions":{"module":"NodeNext","types":[],"noLib":true}}',
    'package.json': '{"name":"@scope/pkg","exports":"./reader.js"}',
    'reader.ts': reader,
    'route.ts': "import { value } from '@scope/pkg'; export const result = value;",
  });
  const file = path.join(root, 'reader.ts');
  const refusals = introducedTypeErrors(root, new Map([[file, reader]]), new Map([[file, 'export const other = 2;']]));
  assert.match(refusals.get(file) ?? '', /TS(2305|2724)/);
});

test('only an export loss warns about unchecked consumers of a referenced project', (context) => {
  const reader = 'export const value = 1; export const other = 2;';
  const root = tempProject(context, {
    'tsconfig.json': '{"files":["route.ts"],"references":[{"path":"./lib"}]}',
    'lib/tsconfig.json': '{"compilerOptions":{"composite":true,"types":[],"noLib":true}}',
    'lib/reader.ts': reader,
    'route.ts': "import { value } from './lib/reader'; export const result = value;",
  });
  const file = path.join(root, 'lib/reader.ts');
  const unchecked = new Map<string, string>();
  const trial = (after: string) =>
    introducedTypeErrors(root, new Map([[file, reader]]), new Map([[file, after]]), undefined, { unchecked });
  trial(reader.replace('1', '3'));
  assert.equal(unchecked.size, 0);
  trial('export const other = 2;');
  assert.match(unchecked.get(file) ?? '', /referencing projects/);
});

test('the type gate reports why a file could not be checked', (context) => {
  const root = tempProject(context, { 'a.ts': 'export const a = 1;\n' });
  const file = path.join(root, 'a.ts');
  const unchecked = new Map<string, string>();
  const refusals = introducedTypeErrors(
    root,
    new Map([[file, 'export const a = 1;\n']]),
    new Map([[file, 'export const a = 2;\n']]),
    undefined,
    { unchecked },
  );
  assert.equal(refusals.size, 0);
  assert.equal(unchecked.size, 1);
  assert.match(unchecked.get(file) ?? '', /no tsconfig\.json found/);
});

// A solution-style root tsconfig, as Vite ships: no options and no files, only a reference to the real config.
function solutionProject(context: test.TestContext, appOptions: object, files: Readonly<Record<string, string>>) {
  const compilerOptions = { types: [], noLib: true, module: 'esnext', moduleResolution: 'bundler', ...appOptions };
  return tempProject(context, {
    'tsconfig.json': JSON.stringify({ files: [], references: [{ path: './tsconfig.app.json' }] }),
    'tsconfig.app.json': JSON.stringify({ compilerOptions, include: ['src'] }),
    ...files,
  });
}

test('the type gate checks a solution-style tsconfig with the referenced options and paths', (context) => {
  const usage = "import { size } from '@/b';\nexport const total: number = size;\n";
  const root = solutionProject(
    context,
    { strict: true, paths: { '@/*': ['./src/*'] } },
    { 'src/b.ts': 'export const size: number = 1;\n', 'src/c.ts': usage },
  );
  const file = path.join(root, 'src', 'c.ts');
  const unchecked = new Map<string, string>();
  const refusals = introducedTypeErrors(
    root,
    new Map([[file, usage]]),
    new Map([[file, usage.replace(': number', ': string')]]),
    undefined,
    { unchecked },
  );
  assert.match(refusals.get(file) ?? '', /TS2322/);
  assert.equal(unchecked.size, 0);
});

test('the type gate keeps the referenced strict setting and reports a file no reference lists', (context) => {
  const lenient = "export function name(value: string | undefined): string {\n  return value ?? '';\n}\n";
  const root = solutionProject(context, { strict: false }, { 'src/name.ts': lenient, 'scripts/tool.ts': lenient });
  const file = path.join(root, 'src', 'name.ts');
  const script = path.join(root, 'scripts', 'tool.ts');
  const loose = lenient.replace(" ?? ''", '');
  const unchecked = new Map<string, string>();
  const refusals = introducedTypeErrors(
    root,
    new Map([
      [file, lenient],
      [script, lenient],
    ]),
    new Map([
      [file, loose],
      [script, loose],
    ]),
    undefined,
    { unchecked },
  );
  assert.deepEqual([...refusals.keys()], []);
  assert.deepEqual([...unchecked.keys()], [script]);
  assert.match(unchecked.get(script) ?? '', /no project referenced by .*tsconfig\.json includes/);
});

test('type gate trials with different preimages reuse the parsed project and its file reads', (context) => {
  const unchanged = 'export const unchanged = 1;\n';
  const root = tempProject(context, { 'tsconfig.json': tsconfig, 'a.ts': 'export const a = 1;\n', 'b.ts': unchanged });
  const file = path.join(root, 'a.ts');
  const baselinePrograms = new Map();
  const trial = (before: string, after: string) =>
    introducedTypeErrors(root, new Map([[file, before]]), new Map([[file, after]]), undefined, { baselinePrograms });
  assert.equal(trial('export const a = 1;\n', 'export const a = 2;\n').size, 0);
  const reads = context.mock.method(ts.sys, 'readFile');
  assert.equal(trial('export const a = 2;\n', 'export const a = 3;\n').size, 0);
  const sourceReads = reads.mock.calls.filter(({ arguments: [name] }) => String(name).endsWith('b.ts'));
  assert.equal(sourceReads.length, 0);
});

test('type gate trials in one run read a solution-style tsconfig and its references once', (context) => {
  const root = solutionProject(context, {}, { 'src/a.ts': 'export const a = 1;\n' });
  const file = path.join(root, 'src', 'a.ts');
  const trial = (run: Parameters<typeof introducedTypeErrors>[4], before: string, after: string) =>
    introducedTypeErrors(root, new Map([[file, before]]), new Map([[file, after]]), undefined, run);
  const run = { baselinePrograms: new Map() };
  assert.equal(trial(run, 'export const a = 1;\n', 'export const a = 2;\n').size, 0);
  const reads = context.mock.method(ts.sys, 'readFile');
  const configReads = () => reads.mock.calls.filter(({ arguments: [name] }) => /tsconfig/.test(String(name))).length;
  assert.equal(trial(run, 'export const a = 2;\n', 'export const a = 3;\n').size, 0);
  assert.equal(configReads(), 0);
  // A new run, such as the next `--watch` pass, reads the configs again.
  assert.equal(trial({ baselinePrograms: new Map() }, 'export const a = 3;\n', 'export const a = 4;\n').size, 0);
  assert.ok(configReads() > 0);
});

function captureLog(context: test.TestContext): string[] {
  const lines: string[] = [];
  context.mock.method(console, 'log', (line: string) => void lines.push(line));
  return lines;
}

test('a preview says formatting will happen on apply, only when formatting is on', (context) => {
  const lines = captureLog(context);
  printRunNotes({ dryRun: true, changedFiles: 1, format: false, staged: false, reversalId: undefined });
  assert.deepEqual(lines, []);
  printRunNotes({ dryRun: true, changedFiles: 1, format: true, staged: false, reversalId: undefined });
  assert.equal(lines.length, 1);
  assert.match(lines[0], /format the edited lines.*--no-format/);
});

test('an applied run explains undo and the working tree after staged fixes', (context) => {
  const lines = captureLog(context);
  printRunNotes({ dryRun: false, changedFiles: 1, format: true, staged: true, reversalId: undefined });
  assert.equal(lines.length, 2);
  assert.match(lines[0], /git add/);
  assert.match(lines[1], /--record-reversal/);
  lines.length = 0;
  printRunNotes({ dryRun: false, changedFiles: 1, format: true, staged: false, reversalId: 'abc' });
  assert.deepEqual(lines, []);
});

test('leftover staged temporary files are listed, never removed', (context) => {
  const root = tempProject(context, { 'a.ts': 'x\n' });
  const leftover = path.join(root, '.loadwise-123e4567-e89b-12d3-a456-426614174000.tmp');
  fs.writeFileSync(leftover, 'original');
  fs.writeFileSync(path.join(root, '.loadwise-notes.tmp'), 'unrelated');
  assert.deepEqual(leftoverTemporaryFiles([path.join(root, 'a.ts')]), [leftover]);
  assert.ok(fs.existsSync(leftover));
});

test('a target claim left by a killed fix run is listed with the leftovers', (context) => {
  const root = tempProject(context, { 'a.ts': 'x\n' });
  const claim = path.join(root, `.loadwise-${'a'.repeat(64)}.reversal-1234-123e4567-e89b-12d3-a456-426614174000.lock`);
  fs.writeFileSync(claim, '');
  assert.deepEqual(leftoverTemporaryFiles([path.join(root, 'a.ts')]), [claim]);
});

test('a refused reversal lists every changed file', (context) => {
  const root = tempProject(context, { 'a.ts': 'one\n', 'b.ts': 'two\n', 'c.ts': 'three\n' });
  const files = ['a.ts', 'b.ts', 'c.ts'].map((name) => path.join(root, name));
  const proof = reversalProof(
    root,
    files.map((file) => ({ file, before: 'old\n', after: fs.readFileSync(file, 'utf8') })),
  );
  assert.equal(reverseTarget(root, proof).length, 3);
  fs.writeFileSync(files[0], 'edited\n');
  fs.writeFileSync(files[2], 'edited\n');
  assert.throws(() => reverseTarget(root, proof), /since the recorded fix: a\.ts, c\.ts$/);
});

// One more importer than the type gate checks for a file that lost an export.
const tooManyImporters = 201;

function importerProject(context: { after(cleanup: () => void): void }, importers: number): string {
  const files: Record<string, string> = {
    'tsconfig.json': tsconfig,
    'reader.ts': 'export const value = 1;\nexport const other = 2;\n',
  };
  for (let index = 0; index < importers; index++)
    files[`route${index}.ts`] = "import { value } from './reader.js';\nexport const result: number = value;\n";
  return tempProject(context, files);
}

test('the type gate says when a file has too many importers to check them all', (context) => {
  const root = importerProject(context, tooManyImporters);
  const readerPath = path.join(root, 'reader.ts');
  const unchecked = new Map<string, string>();
  introducedTypeErrors(
    root,
    new Map([[readerPath, fs.readFileSync(readerPath, 'utf8')]]),
    new Map([[readerPath, 'export const other = 2;\n']]),
    undefined,
    { unchecked },
  );
  assert.match(unchecked.get(readerPath) ?? '', /not every file importing .*reader\.ts was checked/);
});

test('a small project reports no truncated importer scan', (context) => {
  const root = importerProject(context, 1);
  const readerPath = path.join(root, 'reader.ts');
  const unchecked = new Map<string, string>();
  const refusals = introducedTypeErrors(
    root,
    new Map([[readerPath, fs.readFileSync(readerPath, 'utf8')]]),
    new Map([[readerPath, 'export const other = 2;\n']]),
    undefined,
    { unchecked },
  );
  assert.equal(refusals.size, 1);
  assert.equal(unchecked.size, 0);
});

test('a non-LF line separator cannot move a style edit onto an unrelated statement', async () => {
  const { matchFileStyle } = await import('../../../lib/shared/fix/fix-presentation-style.js');
  for (const separator of ['\r', '\u2028', '\u2029']) {
    const text = 'one();\ntwo();\nthree();\n// comment' + separator + 'untouched()\nchanged()\n';
    assert.equal(
      matchFileStyle(() => ts, 'app.ts', text, [{ start: 4, end: 5, beforeRows: ['original()'] }]),
      text,
    );
  }
});

test('Prettier respects package and repository ignore files inside the Git boundary', async (context) => {
  const outer = tempProject(context, {
    '.prettierignore': '**/*.ts\n',
    'repo/.git': 'gitdir: fixture\n',
    'repo/.prettierrc': '{}',
    'repo/.prettierignore': 'packages/app/repo.ts\n',
    'repo/packages/app/.prettierignore': 'local.ts\n',
  });
  const project = path.join(outer, 'repo');
  const root = path.join(project, 'packages', 'app');
  installPrettier(project);
  const { formatInChild } = await import('../../../lib/shared/fix/fix-presentation-prettier.js');
  const files = ['local.ts', 'repo.ts', 'other.ts'].map((name) => ({
    file: path.join(root, name),
    text: 'const  value = 1;\n',
    ranges: [{ start: 0, end: 1 }],
  }));
  const output = await formatInChild({ root, files }, { projectPrettier, loadTs: () => ts });
  assert.deepEqual(
    output.results?.map(({ steps }) => steps.length),
    [0, 0, 1],
  );
});

test('an external EditorConfig cannot style files under an independent project', async (context) => {
  const outer = tempProject(context, {
    '.editorconfig': 'root = true\n[*]\nindent_size = 8\n',
    'project/package.json': '{}',
  });
  const root = path.join(outer, 'project');
  const file = path.join(root, 'app.ts');
  const { formatInChild } = await import('../../../lib/shared/fix/fix-presentation-prettier.js');
  let editorconfig: boolean | undefined;
  await formatInChild(
    { root, files: [{ file, text: 'const value = 1;', ranges: [{ start: 0, end: 1 }] }] },
    {
      projectPrettier: () => ({
        async resolveConfigFile() {
          return null;
        },
        async getFileInfo() {
          return { ignored: false, inferredParser: 'typescript' };
        },
        async resolveConfig(_file, options) {
          editorconfig = options.editorconfig;
          return null;
        },
        async format(text) {
          return text;
        },
      }),
      loadTs: () => ts,
    },
  );
  assert.equal(editorconfig, false);
});

test('a Prettier config above the project boundary is not executed and the lines stay as written', async (context) => {
  const outer = tempProject(context, {});
  const marker = path.join(outer, 'config-ran.txt');
  fs.writeFileSync(
    path.join(outer, 'prettier.config.cjs'),
    `require('node:fs').writeFileSync(${JSON.stringify(marker)}, 'ran'); module.exports = { semi: false };\n`,
  );
  const project = path.join(outer, 'project');
  fs.mkdirSync(project, { recursive: true });
  fs.writeFileSync(path.join(project, 'package.json'), '{}');
  installPrettier(project);
  const file = path.join(project, 'a.ts');
  const text = 'const   value = 1;\n';
  const { formatInChild } = await import('../../../lib/shared/fix/fix-presentation-prettier.js');
  const ts = await import('typescript');
  const output = await formatInChild(
    { root: project, files: [{ file, text, ranges: [{ start: 0, end: 1 }] }] },
    { projectPrettier, loadTs: () => ts },
  );
  assert.equal(fs.existsSync(marker), false);
  // Prettier's defaults would give the lines a style the project may not use.
  assert.deepEqual(output.results?.[0].steps, []);
});

// Like Prettier 2's cosmiconfig search, this lookup loads the JavaScript config it finds.
const loadingLookupPrettier = `const fs = require('node:fs');
const path = require('node:path');
module.exports = {
  version: '2.8.8',
  async resolveConfigFile(file) {
    for (let directory = path.dirname(file); ; directory = path.dirname(directory)) {
      const candidate = path.join(directory, 'prettier.config.cjs');
      if (fs.existsSync(candidate)) return require(candidate) && candidate;
      if (path.dirname(directory) === directory) return null;
    }
  },
  async getFileInfo() { return { ignored: false, inferredParser: 'typescript' }; },
  async resolveConfig() { return null; },
  async format(text) { return text.replace(/ +/g, ' '); },
};
`;

for (const innerConfig of [false, true]) {
  test(`Prettier 2 never runs a config above the boundary to locate it (inner config: ${innerConfig})`, async (context) => {
    const outer = tempProject(context, {});
    const marker = path.join(outer, 'config-ran.txt');
    fs.writeFileSync(
      path.join(outer, 'prettier.config.cjs'),
      `require('node:fs').writeFileSync(${JSON.stringify(marker)}, 'ran'); module.exports = {};\n`,
    );
    const project = path.join(outer, 'project');
    const prettier = path.join(project, 'node_modules', 'prettier');
    fs.mkdirSync(prettier, { recursive: true });
    fs.writeFileSync(path.join(project, 'package.json'), '{}');
    // cosmiconfig passes over an empty config, so a config inside the project does not stop its search.
    if (innerConfig) fs.writeFileSync(path.join(project, '.prettierrc'), '');
    fs.writeFileSync(path.join(prettier, 'package.json'), '{"name":"prettier","main":"index.js"}');
    fs.writeFileSync(path.join(prettier, 'index.js'), loadingLookupPrettier);
    const { formatInChild } = await import('../../../lib/shared/fix/fix-presentation-prettier.js');
    const ts = await import('typescript');
    const output = await formatInChild(
      {
        root: project,
        files: [{ file: path.join(project, 'a.ts'), text: 'const   value = 1;\n', ranges: [{ start: 0, end: 1 }] }],
      },
      { projectPrettier, loadTs: () => ts },
    );
    assert.equal(fs.existsSync(marker), false);
    assert.deepEqual(output.results?.[0].steps, []);
  });
}

test('a Prettier config inside the project is still used', async (context) => {
  const project = tempProject(context, { '.prettierrc.json': '{ "semi": false }\n' });
  installPrettier(project);
  const file = path.join(project, 'a.ts');
  const { formatInChild } = await import('../../../lib/shared/fix/fix-presentation-prettier.js');
  const ts = await import('typescript');
  const output = await formatInChild(
    { root: project, files: [{ file, text: 'const value = 1;\n', ranges: [{ start: 0, end: 1 }] }] },
    { projectPrettier, loadTs: () => ts },
  );
  assert.ok(output.results?.[0].steps.some((step) => !step.includes(';')));
});
