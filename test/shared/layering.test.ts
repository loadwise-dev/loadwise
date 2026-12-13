import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

const sourceDirectory = path.join(packageRoot, 'lib');

function nodeLoader(source: ts.SourceFile) {
  // Bind only this file. Module resolution happens separately using the repository configuration.
  const options: ts.CompilerOptions = { noLib: true, noResolve: true, types: [], target: ts.ScriptTarget.Latest };
  const host = ts.createCompilerHost(options);
  host.getSourceFile = () => source;
  const checker = ts.createProgram([source.fileName], options, host).getTypeChecker();
  type Binding = 'loader' | 'factory' | 'module' | 'resolve';
  const resolved = new Map<ts.Symbol, Binding | undefined>();

  function member(owner: Binding | undefined, name: string): Binding | undefined {
    if (owner === 'module' && name === 'createRequire') return 'factory';
    if (owner === 'module' && name === 'require') return 'loader';
    if (owner === 'loader' && name === 'resolve') return 'resolve';
    return undefined;
  }

  function importsNodeModule(expression: ts.Expression): boolean {
    const call = ts.skipOuterExpressions(expression);
    return (
      ts.isCallExpression(call) &&
      call.expression.kind === ts.SyntaxKind.ImportKeyword &&
      isModuleName(call.arguments[0])
    );
  }

  function receivesNodeModule(parameter: ts.ParameterDeclaration): boolean {
    const callback = parameter.parent;
    if ((!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) || callback.parameters[0] !== parameter)
      return false;
    const call = callback.parent;
    if (!ts.isCallExpression(call) || call.arguments[0] !== callback) return false;
    const method = call.expression;
    return ts.isPropertyAccessExpression(method) && method.name.text === 'then' && importsNodeModule(method.expression);
  }

  function declarationKind(declaration: ts.Declaration): Binding | undefined {
    if (
      ts.isImportEqualsDeclaration(declaration) &&
      ts.isExternalModuleReference(declaration.moduleReference) &&
      isModuleName(declaration.moduleReference.expression)
    )
      return 'module';
    if (ts.isParameter(declaration) && receivesNodeModule(declaration)) return 'module';
    if (ts.isVariableDeclaration(declaration) && declaration.initializer) return binding(declaration.initializer);
    if (ts.isBindingElement(declaration)) {
      const key = declaration.propertyName ?? declaration.name;
      const computed = ts.isComputedPropertyName(key);
      const literal = computed ? ts.skipOuterExpressions(key.expression) : key;
      if (!ts.isStringLiteralLike(literal) && (computed || !ts.isIdentifier(literal))) return undefined;
      const owner = declaration.parent.parent;
      if (ts.isParameter(owner) && receivesNodeModule(owner)) return member('module', literal.text);
      if (ts.isVariableDeclaration(owner) && owner.initializer) return member(binding(owner.initializer), literal.text);
    }
    if (ts.isImportSpecifier(declaration) || ts.isNamespaceImport(declaration) || ts.isImportClause(declaration)) {
      const statement = ts.findAncestor(declaration, ts.isImportDeclaration);
      if (statement && isModuleName(statement.moduleSpecifier))
        return ts.isImportSpecifier(declaration)
          ? member('module', (declaration.propertyName ?? declaration.name).text)
          : 'module';
    }
    return undefined;
  }

  function isModuleName(node: ts.Node | undefined): boolean {
    return !!node && ts.isStringLiteralLike(node) && (node.text === 'module' || node.text === 'node:module');
  }
  function binding(expression: ts.Expression): Binding | undefined {
    if (ts.isParenthesizedExpression(expression) || ts.isAsExpression(expression) || ts.isNonNullExpression(expression))
      return binding(expression.expression);
    if (ts.isAwaitExpression(expression)) {
      const awaited = ts.skipOuterExpressions(expression.expression);
      if (importsNodeModule(awaited)) return 'module';
      return binding(awaited);
    }
    if (ts.isCallExpression(expression)) {
      const callee = binding(expression.expression);
      if (callee === 'factory') return 'loader';
      if (callee === 'loader' && isModuleName(expression.arguments[0])) return 'module';
    }
    if (ts.isPropertyAccessExpression(expression)) return member(binding(expression.expression), expression.name.text);
    if (ts.isElementAccessExpression(expression) && ts.isStringLiteralLike(expression.argumentExpression))
      return member(binding(expression.expression), expression.argumentExpression.text);
    if (!ts.isIdentifier(expression)) return undefined;
    const symbol = checker.getSymbolAtLocation(expression);
    const declaration = symbol?.declarations?.[0];
    if (!symbol || !declaration) {
      if (expression.text === 'require') return 'loader';
      if (expression.text === 'module') return 'module';
      return undefined;
    }
    if (!resolved.has(symbol)) {
      resolved.set(symbol, undefined);
      resolved.set(symbol, declarationKind(declaration));
    }
    return resolved.get(symbol);
  }

  return (callee: ts.Expression): boolean => {
    const kind = binding(callee);
    return kind === 'loader' || kind === 'resolve';
  };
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
  const isLoader = /\b(?:require|createRequire)\b|node:module|['"]module['"]/.test(source.text)
    ? nodeLoader(source)
    : () => false;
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
        const direct = ts.skipOuterExpressions(argument);
        const selected = dynamicImport ? importArgument(direct) : direct;
        const specifier = selected && ts.skipOuterExpressions(selected);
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

test('layer checks recognize loaders from an awaited Node module import', () => {
  const source = ts.createSourceFile(
    'example.ts',
    [
      "const { createRequire } = await import('node:module');",
      'const load = createRequire(import.meta.url);',
      "load('./deferred');",
    ].join('\n'),
    ts.ScriptTarget.Latest,
  );
  assert.deepEqual(moduleNames(source), ['node:module', './deferred']);
});

test('layer checks follow Node import assignments and direct import callbacks', () => {
  const source = ts.createSourceFile(
    'example.cts',
    [
      "import Module = require('node:module');",
      "Module.createRequire(__filename)('../security/check');",
      "import('module').then(({createRequire: factory}) => factory(__filename)('../performance/check'));",
      "import('node:module').then(mod => mod.createRequire(__filename)('../shared/check'));",
      "import('other').then(({createRequire}) => createRequire()('./ignored'));",
      "import('module').then(done, ({createRequire}) => createRequire()('./ignored'));",
    ].join('\n'),
    ts.ScriptTarget.Latest,
  );
  assert.deepEqual(moduleNames(source), [
    'node:module',
    '../security/check',
    'module',
    '../performance/check',
    'node:module',
    '../shared/check',
    'other',
    'module',
  ]);
});

test('layer checks distinguish literal destructuring keys from dynamic keys', () => {
  const source = ts.createSourceFile(
    'example.cts',
    [
      "const {'require': load} = module; load('./quoted');",
      "import('node:module').then(({['createRequire']: make}) => make(__filename)('./computed'));",
      "const {[require]: dynamic} = module; dynamic('./ignored');",
    ].join('\n'),
    ts.ScriptTarget.Latest,
  );
  assert.deepEqual(moduleNames(source), ['./quoted', 'node:module', './computed']);
});

test('layer checks distinguish Node loaders from shadowed functions and unrelated factories', () => {
  const source = ts.createSourceFile(
    'example.cts',
    [
      "module.require(('./common')); require.resolve('./resolved');",
      "import(('./lazy'));",
      "function shadow(require, module) { require('./ignored'); module.require('./ignored'); }",
      "const {createRequire} = fake; createRequire()('./ignored'); fake.createRequire()('./ignored');",
    ].join('\n'),
    ts.ScriptTarget.Latest,
  );
  assert.deepEqual(moduleNames(source), ['./common', './resolved', './lazy']);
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
