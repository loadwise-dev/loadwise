import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { rootOwners } from '../../../lib/performance/analysis/root-owners.js';
import { analyzeSources, performanceAnalyzers } from '../../../lib/performance/projects.js';
import type { SourceAnalyzer } from '../../../lib/performance/types/source-analyzer.js';
import type { FileMap } from '../../types/project-files.js';

const root = path.resolve('/repo');
const at = (...segments: string[]) => path.join(root, ...segments);
const canonical = (file: string) => path.resolve(file).toLowerCase();

test('the innermost config folder owns a shared root; unowned roots stay with every config', () => {
  const core = at('core', 'src', 'index.ts');
  const app = at('app', 'src', 'main.ts');
  const shared = at('shared', 'util.ts');
  const nested = at('app', 'nested', 'deep.ts');
  const analyzes = rootOwners(
    [
      { config: at('app', 'tsconfig.json'), fileNames: [app, core, shared, nested] },
      { config: at('core', 'tsconfig.json'), fileNames: [core] },
      { config: at('app', 'nested', 'tsconfig.json'), fileNames: [nested] },
      { config: at('tsconfig.json'), excludedRoots: new Set([canonical(app)]), fileNames: [app] },
    ],
    canonical,
  );
  assert.equal(analyzes(at('app', 'tsconfig.json'), app), true);
  assert.equal(analyzes(at('tsconfig.json'), app), false, 'an excluded root is not claimed');
  assert.equal(analyzes(at('app', 'tsconfig.json'), core), false);
  assert.equal(analyzes(at('core', 'tsconfig.json'), core), true);
  assert.equal(analyzes(at('app', 'tsconfig.json'), nested), false);
  assert.equal(analyzes(at('app', 'nested', 'tsconfig.json'), nested), true);
  assert.equal(analyzes(at('app', 'tsconfig.json'), shared), true);
  assert.equal(analyzes(at('core', 'tsconfig.json'), shared), true);
});

function write(directory: string, files: FileMap) {
  for (const [name, contents] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), contents);
  }
}

test('packages that include a sibling package analyze its sources once and report them once', (context) => {
  const directory = tempDirectory(context, 'loadwise-root-owners-');
  const packageCount = 6;
  const compilerOptions = '"compilerOptions":{"target":"ES2022","strict":true,"rootDir":".."}';
  const files: FileMap = {
    'core/tsconfig.json': `{${compilerOptions},"include":["src"]}`,
    'core/src/send.ts': 'export async function send(message: string) {}\nexport async function warn() { send("x"); }\n',
  };
  for (let index = 0; index < packageCount; index++) {
    files[`app${index}/tsconfig.json`] = `{${compilerOptions},"include":["src","../core/src"]}`;
    files[`app${index}/src/use.ts`] =
      'import { send } from "../../core/src/send";\nexport async function run() { send("y"); }\n';
  }
  write(directory, files);
  const analyses = new Map<string, number>();
  const counting: SourceAnalyzer = {
    pillar: 'performance',
    analyzeFile(program, sourceFile, policy) {
      analyses.set(sourceFile.fileName, (analyses.get(sourceFile.fileName) ?? 0) + 1);
      return performanceAnalyzers[0].analyzeFile(program, sourceFile, policy);
    },
  };
  const configs = ['core', ...Array.from({ length: packageCount }, (_, index) => `app${index}`)].map((name) =>
    path.join(directory, name, 'tsconfig.json'),
  );
  const { findings } = analyzeSources({ project: configs, files: [], analyzers: [counting] });
  assert.deepEqual([...new Set(analyses.values())], [1], 'every source is analyzed by one program');
  const floating = findings.filter((finding) => finding.ruleId === 'floating-promise').map((finding) => finding.file);
  assert.equal(floating.length, packageCount + 1);
  assert.equal(floating.filter((file) => file?.endsWith('core/src/send.ts')).length, 1);
});

function sharedSendProjects(directory: string, appFiles: FileMap) {
  write(directory, {
    'core/tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true},"include":["src"]}',
    'core/src/send.ts': 'export async function notify() {\n  deliver();\n}\n',
    'app/tsconfig.json': '{"compilerOptions":{"target":"ES2022","strict":true},"include":["src","../core/src"]}',
    ...appFiles,
  });
  const configs = ['core', 'app'].map((name) => path.join(directory, name, 'tsconfig.json'));
  return analyzeSources({ project: configs, files: [], analyzers: performanceAnalyzers }).findings.filter(
    (finding) => finding.ruleId === 'floating-promise' && finding.file?.endsWith('core/src/send.ts'),
  );
}

test('a shared root stays analyzed by a package whose global declarations type it differently', (context) => {
  const variants: FileMap[] = [
    { 'app/src/globals.d.ts': 'declare function deliver(): Promise<string>;\n' },
    { 'app/src/globals.ts': 'declare function deliver(): Promise<string>;\n' },
    { 'app/src/globals.ts': 'export {};\ndeclare global {\n  function deliver(): Promise<string>;\n}\n' },
  ];
  for (const globals of variants) {
    const directory = tempDirectory(context, 'loadwise-root-owners-globals-');
    assert.equal(sharedSendProjects(directory, globals).length, 1, Object.keys(globals)[0]);
  }
});

test('a shared root stays analyzed by a package with other type-relevant options', (context) => {
  const directory = tempDirectory(context, 'loadwise-root-owners-options-');
  const analyses = new Map<string, number>();
  const counting: SourceAnalyzer = {
    pillar: 'performance',
    analyzeFile(_program, sourceFile) {
      analyses.set(sourceFile.fileName, (analyses.get(sourceFile.fileName) ?? 0) + 1);
      return [];
    },
  };
  write(directory, {
    'core/tsconfig.json': '{"compilerOptions":{"strict":true},"include":["src"]}',
    'core/src/send.ts': 'export const sent = 1;\n',
    'app/tsconfig.json': '{"compilerOptions":{"strict":false},"include":["src","../core/src"]}',
    'app/src/use.ts': 'export const used = 1;\n',
  });
  const configs = ['core', 'app'].map((name) => path.join(directory, name, 'tsconfig.json'));
  analyzeSources({ project: configs, files: [], analyzers: [counting] });
  const shared = [...analyses].find(([file]) => file.endsWith('core/src/send.ts'));
  assert.equal(shared?.[1], 2, 'strict and loose programs each analyze the shared file');
});

function countingAnalyses() {
  const analyses = new Map<string, number>();
  const analyzer: SourceAnalyzer = {
    pillar: 'performance',
    analyzeFile(program, sourceFile, policy) {
      analyses.set(sourceFile.fileName, (analyses.get(sourceFile.fileName) ?? 0) + 1);
      return performanceAnalyzers[0].analyzeFile(program, sourceFile, policy);
    },
  };
  return { analyses, analyzer };
}

// Each package maps `@lib/*` from its own folder, as monorepo configs do, so the mappings differ as written.
function mappedLibraryProjects(directory: string, coreLibrary: string, appLibrary: (index: number) => string) {
  const config = (library: string, include: string) =>
    `{"compilerOptions":{"target":"ES2022","strict":true,"allowJs":true,"baseUrl":".",` +
    `"paths":{"@lib/*":["../${library}/*"]}},"include":[${include}]}`;
  const appCount = 3;
  const files: FileMap = {
    'core/tsconfig.json': config(coreLibrary, '"src"'),
    'core/src/send.ts': 'import { deliver } from "@lib/deliver";\nexport async function notify() {\n  deliver();\n}\n',
    'lib/deliver.ts': 'export async function deliver() {}\n',
    'sync-lib/deliver.ts': 'export function deliver() {}\n',
  };
  for (let index = 0; index < appCount; index++) {
    files[`app${index}/tsconfig.json`] = config(appLibrary(index), '"src","jest.config.js","../core/src"');
    files[`app${index}/jest.config.js`] = 'const base = require("./base");\nmodule.exports = { ...base };\n';
    files[`app${index}/src/main.ts`] = 'import "./styles.css";\nexport const ready = true;\n';
  }
  write(directory, files);
  const configs = ['core', ...Array.from({ length: appCount }, (_, index) => `app${index}`)].map((name) =>
    path.join(directory, name, 'tsconfig.json'),
  );
  const { analyses, analyzer } = countingAnalyses();
  const { findings } = analyzeSources({ project: configs, files: [], analyzers: [analyzer] });
  const shared = [...analyses].find(([file]) => file.endsWith('core/src/send.ts'))?.[1];
  const floating = findings.filter(
    (finding) => finding.ruleId === 'floating-promise' && finding.file?.endsWith('core/src/send.ts'),
  );
  return { shared, floating: floating.length };
}

test('packages whose own mappings, CommonJS configs and stylesheet imports agree analyze a shared root once', (context) => {
  const directory = tempDirectory(context, 'loadwise-root-owners-mapped-');
  assert.deepEqual(
    mappedLibraryProjects(directory, 'lib', () => 'lib'),
    { shared: 1, floating: 1 },
  );
});

test('a shared root stays analyzed by a package that maps its imports to another module', (context) => {
  const directory = tempDirectory(context, 'loadwise-root-owners-remapped-');
  // Only the package that maps `deliver` to the async module sees the floating promise in the shared root.
  const result = mappedLibraryProjects(directory, 'sync-lib', (index) => (index === 0 ? 'lib' : 'sync-lib'));
  assert.deepEqual(result, { shared: 2, floating: 1 });
});
