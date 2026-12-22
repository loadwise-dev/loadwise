import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { compilerTsconfig } from '../../lib/shared/js-engine-fallback.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { resolveEngineBinary } from '../../lib/shared/system/engine-binary.js';
import { syntaxOperation } from '../../lib/shared/system/syntax-engine.js';
import { tempProject } from './temp-project.js';

const isBuilt = Boolean(resolveEngineBinary({ packageRoot, environment: process.env, cwd: process.cwd() }));
const needsEngine = { skip: !isBuilt && 'no Go engine binary' };
const sources = { 'src/a.ts': 'export const a = 1;\n', 'src/b.ts': 'export const b = 2;\n', 'other/c.ts': '' };

const cases: Record<string, Record<string, string>> = {
  'comments and trailing commas': {
    'tsconfig.json': '// comment\n{ /* block */ "include": ["src",], "compilerOptions": { "strict": true, }, }\n',
  },
  'include with exclude': { 'tsconfig.json': '{ "include": ["**/*.ts"], "exclude": ["other"] }' },
  'explicit files': { 'tsconfig.json': '{ "files": ["src/b.ts"] }' },
  'references only': { 'tsconfig.json': '{ "files": [], "references": [{ "path": "./other" }] }' },
  'extends chain': {
    'tsconfig.json': '{ "extends": "./base/middle.json" }',
    'base/middle.json': '{ "extends": ["./root.json"] }',
    'base/root.json': '{ "include": ["../src"] }',
  },
  'missing base': { 'tsconfig.json': '{ "extends": "@missing/base", "include": ["src"] }' },
  'broken syntax': { 'tsconfig.json': '{ "include": ["src"' },
  'not an object': { 'tsconfig.json': 'nonsense' },
  empty: { 'tsconfig.json': '' },
  'JavaScript config': { 'jsconfig.json': '{ "include": ["src"] }', 'src/d.js': '' },
  'missing config': {},
};

function comparable(reading: ReturnType<typeof compilerTsconfig>) {
  const resolve = (file: string) => path.resolve(file).toLowerCase();
  return {
    ...reading,
    files: reading.files?.map(resolve).sort() ?? null,
    extendedFiles: reading.extendedFiles.map(resolve).sort(),
  };
}

for (const [name, files] of Object.entries(cases)) {
  test(`the Go engine reads a tsconfig as the compiler does: ${name}`, needsEngine, (context) => {
    const directory = tempProject(context, { ...sources, ...files });
    const config = path.join(directory, 'jsconfig.json' in files ? 'jsconfig.json' : 'tsconfig.json');
    // The compiler aborts on a broken config it is given with backslashes, so it reads the path as it spells it.
    const compiled = compilerTsconfig(config.replaceAll(path.sep, '/'));
    assert.deepEqual(comparable(syntaxOperation('tsconfig', { config })), comparable(compiled));
  });
}
