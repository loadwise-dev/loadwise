import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

const sourceDirectory = path.join(packageRoot, 'lib');

function moduleNames(source: ts.SourceFile): string[] {
  const names: string[] = [];
  const loaders = new Set(['require']);
  const factories = new Set(['createRequire']);
  function visit(node: ts.Node): void {
    if (ts.isImportSpecifier(node) && node.propertyName?.text === 'createRequire') factories.add(node.name.text);
    if (
      ts.isVariableDeclaration(node) &&
      ts.isIdentifier(node.name) &&
      node.initializer &&
      ts.isCallExpression(node.initializer) &&
      isFactory(node.initializer.expression)
    )
      loaders.add(node.name.text);
    if (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) {
      if (node.moduleSpecifier && ts.isStringLiteralLike(node.moduleSpecifier)) names.push(node.moduleSpecifier.text);
    } else if (ts.isExternalModuleReference(node) && ts.isStringLiteralLike(node.expression))
      names.push(node.expression.text);
    else if (
      ts.isImportTypeNode(node) &&
      ts.isLiteralTypeNode(node.argument) &&
      ts.isStringLiteral(node.argument.literal)
    )
      names.push(node.argument.literal.text);
    else if (ts.isCallExpression(node)) {
      const [specifier] = node.arguments;
      const callee = node.expression;
      if (
        specifier &&
        ts.isStringLiteralLike(specifier) &&
        (callee.kind === ts.SyntaxKind.ImportKeyword ||
          (ts.isIdentifier(callee) && loaders.has(callee.text)) ||
          (ts.isCallExpression(callee) && isFactory(callee.expression)))
      )
        names.push(specifier.text);
    }
    ts.forEachChild(node, visit);
  }
  function isFactory(expression: ts.Expression): boolean {
    return ts.isIdentifier(expression)
      ? factories.has(expression.text)
      : ts.isPropertyAccessExpression(expression) && expression.name.text === 'createRequire';
  }
  visit(source);
  return names;
}

function sourcePath(file: string): string | undefined {
  const relative = path.relative(sourceDirectory, file).replaceAll('\\', '/');
  return relative.startsWith('../') || path.isAbsolute(relative) ? undefined : relative;
}

// Editor consumes the checkers. Other areas can depend on shared code and their own files.
function crossings(fileNames: readonly string[], options: ts.CompilerOptions): string[] {
  const cache = ts.createModuleResolutionCache(
    packageRoot,
    ts.sys.useCaseSensitiveFileNames ? (name) => name : (name) => name.toLowerCase(),
    options,
  );

  const dependencies: string[] = [];
  for (const file of fileNames) {
    const from = sourcePath(file);
    if (!from || from.startsWith('editor/') || file.endsWith('.d.ts')) continue;
    const source = ts.createSourceFile(file, fs.readFileSync(file, 'utf8'), ts.ScriptTarget.Latest);
    for (const specifier of moduleNames(source)) {
      const target = ts.resolveModuleName(specifier, file, options, ts.sys, cache).resolvedModule;
      if (!target) continue;
      const to = sourcePath(target.resolvedFileName);
      if (!to || to.startsWith('shared/') || from.split('/')[0] === to.split('/')[0]) continue;
      dependencies.push(from + ' -> ' + to);
    }
  }
  return dependencies.sort();
}

test('layer checks recognize static module loads without counting comments', () => {
  const source = ts.createSourceFile(
    'example.ts',
    [
      "import { createRequire as factory } from 'node:module';",
      'const load = factory(import.meta.url);',
      "load('#internal'); require('./other'); import(`./lazy`);",
      "// require('./comment')",
      "type Name = import('./types').Name;",
    ].join('\n'),
    ts.ScriptTarget.Latest,
  );
  assert.deepEqual(moduleNames(source), ['node:module', '#internal', './other', './lazy', './types']);
});

test('imports across checker boundaries match the recorded dependencies', () => {
  const baseline = path.join(packageRoot, 'test/shared/layering.txt');
  const config = ts.readConfigFile(path.join(packageRoot, 'tsconfig.json'), ts.sys.readFile);
  assert.equal(config.error, undefined);
  const { options, fileNames, errors } = ts.parseJsonConfigFileContent(config.config, ts.sys, packageRoot);
  assert.deepEqual(errors, []);
  assert.ok(fileNames.length > 0);
  const current = crossings(fileNames, options);
  assert.deepEqual(current, fs.readFileSync(baseline, 'utf8').trim().split(/\r?\n/));
});
