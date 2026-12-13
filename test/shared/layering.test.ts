import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

const sourceDirectory = path.join(packageRoot, 'lib');

function loaderBindings(source: ts.SourceFile) {
  const loaders = new Set(['require']);
  const factories = new Set(['createRequire']);
  const aliases: [string, ts.Expression][] = [];
  function collect(node: ts.Node): void {
    if (ts.isImportSpecifier(node) && node.propertyName?.text === 'createRequire') factories.add(node.name.text);
    if (ts.isVariableDeclaration(node) && node.initializer) {
      if (ts.isIdentifier(node.name)) aliases.push([node.name.text, node.initializer]);
      else if (ts.isObjectBindingPattern(node.name)) {
        for (const element of node.name.elements) {
          if (
            ts.isIdentifier(element.name) &&
            (element.propertyName ?? element.name).getText(source) === 'createRequire'
          )
            factories.add(element.name.text);
        }
      }
    }
    ts.forEachChild(node, collect);
  }
  function isFactory(expression: ts.Expression): boolean {
    return ts.isIdentifier(expression)
      ? factories.has(expression.text)
      : ts.isPropertyAccessExpression(expression) && expression.name.text === 'createRequire';
  }
  function isLoader(expression: ts.Expression): boolean {
    return (
      (ts.isIdentifier(expression) && loaders.has(expression.text)) ||
      (ts.isCallExpression(expression) && isFactory(expression.expression))
    );
  }
  // Deferred function bodies can refer to loaders declared later in the file.
  collect(source);
  let previousCount = 0;
  while (previousCount !== loaders.size + factories.size) {
    previousCount = loaders.size + factories.size;
    for (const [name, initializer] of aliases) {
      if (isFactory(initializer)) factories.add(name);
      if (isLoader(initializer)) loaders.add(name);
    }
  }
  return isLoader;
}

function importArgument(argument: ts.Expression): ts.Expression | undefined {
  if (!ts.isCallExpression(argument)) return argument;
  const callee = argument.expression;
  if (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'resolve' &&
    ts.isMetaProperty(callee.expression) &&
    callee.expression.keywordToken === ts.SyntaxKind.ImportKeyword
  )
    return argument.arguments[0];
  return undefined;
}

function moduleNames(source: ts.SourceFile): string[] {
  const names: string[] = [];
  const isLoader = loaderBindings(source);
  function visit(node: ts.Node): void {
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
      const [argument] = node.arguments;
      const dynamicImport = node.expression.kind === ts.SyntaxKind.ImportKeyword;
      if (argument && (dynamicImport || isLoader(node.expression))) {
        const specifier = dynamicImport ? importArgument(argument) : argument;
        if (specifier && ts.isStringLiteralLike(specifier)) names.push(specifier.text);
      }
    }
    ts.forEachChild(node, visit);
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

test('layer checks include deferred CommonJS aliases and resolved dynamic imports', () => {
  const source = ts.createSourceFile(
    'example.cts',
    [
      "function later() { indirect('./deferred'); }",
      "const {createRequire: makeLoader} = require('node:module');",
      'const load = makeLoader(__filename);',
      'const indirect = load;',
      "const alias = require; alias('./alias');",
      "async function lazy() { await import(import.meta.resolve('./dynamic')); }",
      "import.meta.resolve('./unused');",
    ].join('\n'),
    ts.ScriptTarget.Latest,
  );
  assert.deepEqual(moduleNames(source), ['./deferred', 'node:module', './alias', './dynamic']);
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
