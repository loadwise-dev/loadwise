// Watch mode and the editor build each new program from the syntax trees of the files that did not
// change. A rule fact derived from another file must follow that file, not the reused tree.
import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import type { CompilerOptions, Program, SourceFile } from 'typescript';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import type { Finding } from '../../../lib/shared/types.js';

type FileMap = Readonly<Record<string, string>>;

const root = packagePath('test/performance/virtual-project');
const options: CompilerOptions = {
  target: ts.ScriptTarget.ES2022,
  module: ts.ModuleKind.NodeNext,
  moduleResolution: ts.ModuleResolutionKind.NodeNext,
  strict: true,
  experimentalDecorators: true,
  skipLibCheck: true,
  types: [],
  lib: ['lib.es2022.d.ts'],
};

// Programs over in-memory files that hand out the same SourceFile for a file whose text did not
// change, as the watch compiler host does.
function createWatchLikeHost() {
  const reused = new Map<string, SourceFile>();
  const base = ts.createCompilerHost(options, true);
  const bundledLibs = path.dirname(ts.getDefaultLibFilePath(options));
  // Packages must come from the fixture, not from an install above the repository.
  const allowPhysical = (name: string): boolean =>
    !path.resolve(name).split(path.sep).includes('node_modules') || path.resolve(name).startsWith(bundledLibs);
  return (files: FileMap): Program => {
    const overlay = new Map(Object.entries(files).map(([name, text]) => [path.resolve(root, name), text]));
    const isOverlayDirectory = (name: string): boolean =>
      [...overlay.keys()].some((file) => file.startsWith(path.resolve(name) + path.sep));
    const host: ts.CompilerHost = {
      ...base,
      fileExists: (name) => overlay.has(path.resolve(name)) || (allowPhysical(name) && base.fileExists(name)),
      readFile: (name) => overlay.get(path.resolve(name)) ?? (allowPhysical(name) ? base.readFile(name) : undefined),
      directoryExists: (name) =>
        isOverlayDirectory(name) || (allowPhysical(name) && base.directoryExists?.(name) === true),
      realpath: (name) => name,
      getSourceFile: (name, version, ...rest) => {
        const text = overlay.get(path.resolve(name));
        if (text === undefined) return base.getSourceFile(name, version, ...rest);
        const key = `${path.resolve(name)}\n${text}`;
        const known = reused.get(key) ?? ts.createSourceFile(name, text, version, true);
        reused.set(key, known);
        return known;
      },
    };
    const roots = [...overlay.keys()].filter((name) => !name.includes(`${path.sep}node_modules${path.sep}`));
    return ts.createProgram(roots, options, host);
  };
}

const typeormStub = `export class Repository<T> {
  findOneBy(filter: object): Promise<T | null>;
  save(entity: object): Promise<T>;
  create(entity: object): T;
}
export declare function Column(options?: object): PropertyDecorator;
export declare function Entity(): ClassDecorator;`;
const handler = `import type { Repository } from 'typeorm';
import type { Account } from './account.js';
declare const accounts: Repository<Account>;
export async function claim(handle: string) {
  const found = await accounts.findOneBy({ handle });
  if (found) throw new Error('taken');
  return accounts.save(accounts.create({ handle }));
}`;
const entity = (options: string) => `import { Column, Entity } from 'typeorm';
@Entity()
export class Account {
  @Column() id!: number;
  @Column(${options}) handle!: string;
}`;

function raceFindings(program: Program): Finding[] {
  const sourceFile = program.getSourceFile(path.resolve(root, 'claim.ts'));
  assert.ok(sourceFile);
  return analyzeFile(program, sourceFile).filter((finding: Finding) => finding.ruleId === 'find-then-create-race');
}

test('find-then-create-race follows a unique column added to an unchanged handler entity', () => {
  const programFor = createWatchLikeHost();
  const files = { 'node_modules/typeorm/index.d.ts': typeormStub, 'claim.ts': handler };
  const before = programFor({ ...files, 'account.ts': entity('') });
  const after = programFor({ ...files, 'account.ts': entity('{ unique: true }') });
  assert.equal(
    before.getSourceFile(path.resolve(root, 'claim.ts')),
    after.getSourceFile(path.resolve(root, 'claim.ts')),
    'the handler syntax tree is reused',
  );
  assert.equal(raceFindings(before).length, 1);
  assert.deepEqual(raceFindings(after), []);
});
