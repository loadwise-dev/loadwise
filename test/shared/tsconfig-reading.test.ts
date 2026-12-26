import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { readTsconfig } from '../../lib/shared/tsconfig-reading.js';
import { tempProject } from './temp-project.js';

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

interface Reading {
  files: string[] | null;
  extendedFiles?: string[];
  hasReferences?: boolean;
}

// What TypeScript 6.0.3 read from the same files, by paths in the project.
const readings: Record<string, Reading> = {
  'comments and trailing commas': { files: ['src/a.ts', 'src/b.ts'] },
  'include with exclude': { files: ['src/a.ts', 'src/b.ts'] },
  'explicit files': { files: ['src/b.ts'] },
  'references only': { files: [], hasReferences: true },
  'extends chain': { files: ['src/a.ts', 'src/b.ts'], extendedFiles: ['base/middle.json', 'base/root.json'] },
  'missing base': { files: ['src/a.ts', 'src/b.ts'] },
  'broken syntax': { files: ['src/a.ts', 'src/b.ts'] },
  'not an object': { files: ['other/c.ts', 'src/a.ts', 'src/b.ts'] },
  empty: { files: ['other/c.ts', 'src/a.ts', 'src/b.ts'] },
  'JavaScript config': { files: ['src/a.ts', 'src/b.ts', 'src/d.js'] },
  'missing config': { files: null },
};

for (const [name, files] of Object.entries(cases)) {
  test(`a tsconfig is read as the TypeScript compiler reads it: ${name}`, (context) => {
    const directory = tempProject(context, { ...sources, ...files });
    const reading = readTsconfig(path.join(directory, 'jsconfig.json' in files ? 'jsconfig.json' : 'tsconfig.json'));
    const relative = (file: string) => path.relative(directory, file).replaceAll(path.sep, '/');
    assert.deepEqual(
      {
        ...reading,
        files: reading.files?.map(relative).sort() ?? null,
        extendedFiles: reading.extendedFiles.map(relative).sort(),
      },
      { extendedFiles: [], hasReferences: false, ...readings[name] },
    );
  });
}
