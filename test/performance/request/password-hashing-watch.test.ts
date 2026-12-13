import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { createRuleContext } from '../helpers.js';
import { checkPasswordHashing } from '../../../lib/performance/request/password-hashing.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import type { CompilerOptions, Node, Program, SourceFile } from 'typescript';

const root = packagePath('test/performance/virtual-project');
const options: CompilerOptions = {
  target: ts.ScriptTarget.ES2022,
  module: ts.ModuleKind.NodeNext,
  moduleResolution: ts.ModuleResolutionKind.NodeNext,
  strict: true,
  skipLibCheck: true,
  types: [],
  lib: ['lib.es2022.d.ts'],
};
const helperSource = `import * as bcrypt from 'bcrypt';
export function hashPassword(password: string) {
  return bcrypt.hashSync(password, 10);
}`;
const bcryptTypes = 'export function hashSync(data: string, rounds: number): string;';

// Builds each program the way a watch refresh does: an unchanged file keeps its SourceFile and nodes.
function createWatchedPrograms() {
  const sourceFiles = new Map<string, SourceFile>();
  const host = ts.createCompilerHost(options, true);
  const readPhysical = host.readFile.bind(host);
  const physicalSourceFile = host.getSourceFile.bind(host);
  let files = new Map<string, string>();
  let previous: Program | undefined;
  // Packages come from the fixture only; an install above the repository would change resolution.
  const bundledLibs = path.resolve(path.dirname(ts.getDefaultLibFilePath(options)));
  const isPhysical = (name: string) =>
    !path.resolve(name).split(path.sep).includes('node_modules') || path.resolve(name).startsWith(bundledLibs);
  host.readFile = (name) => files.get(path.resolve(name)) ?? (isPhysical(name) ? readPhysical(name) : undefined);
  host.fileExists = (name) => files.has(path.resolve(name)) || (isPhysical(name) && ts.sys.fileExists(name));
  host.directoryExists = (name) =>
    [...files.keys()].some((file) => file.startsWith(path.resolve(name) + path.sep)) ||
    (isPhysical(name) && ts.sys.directoryExists(name));
  host.getSourceFile = (name, version, ...rest) => {
    const text = files.get(path.resolve(name));
    if (text === undefined) return physicalSourceFile(name, version, ...rest);
    const key = `${path.resolve(name)}\0${text}`;
    let sourceFile = sourceFiles.get(key);
    if (!sourceFile) sourceFiles.set(key, (sourceFile = ts.createSourceFile(name, text, version, true)));
    return sourceFile;
  };
  return (contents: Record<string, string>): Program => {
    files = new Map(Object.entries(contents).map(([name, text]) => [path.resolve(root, name), text]));
    const roots = Object.keys(contents)
      .filter((name) => !name.startsWith('node_modules/'))
      .map((name) => path.resolve(root, name));
    previous = ts.createProgram(roots, options, host, previous);
    return previous;
  };
}

function helperFindings(program: Program): string[] {
  const helper = program.getSourceFile(path.resolve(root, 'src/helper.ts'));
  assert.ok(helper);
  const found: string[] = [];
  const context = createRuleContext(program, { report: (_node: Node, ruleId: string) => found.push(ruleId) });
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) checkPasswordHashing(node, context);
    ts.forEachChild(node, visit);
  })(helper);
  return found;
}

test('a sync hash helper follows async callers added and removed in another file between refreshes', () => {
  const build = createWatchedPrograms();
  const project = (other: string) => ({
    'node_modules/bcrypt/index.d.ts': bcryptTypes,
    'src/helper.ts': helperSource,
    'src/other.ts': other,
  });
  const uncalled = build(project('export const placeholder = 1;'));
  assert.deepEqual(helperFindings(uncalled), []);

  const called = build(
    project(
      "import { hashPassword } from './helper.js';\nexport async function signup(password: string) { return hashPassword(password); }",
    ),
  );
  assert.equal(
    called.getSourceFile(path.resolve(root, 'src/helper.ts')),
    uncalled.getSourceFile(path.resolve(root, 'src/helper.ts')),
  );
  assert.deepEqual(helperFindings(called), ['password-hash-sync-in-async']);

  const removed = build(project('export const placeholder = 2;'));
  assert.deepEqual(helperFindings(removed), []);
});
