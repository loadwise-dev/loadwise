import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

// The bundled and native compilers number most SyntaxKind members differently, and a few flag members too.
// A constant built from them when a module loads keeps the numbers of whichever compiler was live then,
// so it silently misreads the other compiler's tree. Read them inside a function, or build the table with
// syntaxKindSet / syntaxKindMap from lib/shared/analysis/compiler.ts.
const differingFlagMembers: Record<string, ReadonlySet<string>> = {
  TypeFlags: new Set(['Intrinsic']),
  SymbolFlags: new Set([
    'All',
    'PropertyExcludes',
    'GetAccessorExcludes',
    'SetAccessorExcludes',
    'AccessorExcludes',
    'Classifiable',
  ]),
  NodeFlags: new Set([
    'NestedNamespace',
    'Namespace',
    'OptionalChain',
    'ExportContext',
    'ContainsThis',
    'HasImplicitReturn',
    'HasExplicitReturn',
    'GlobalAugmentation',
    'HasAsyncFunctions',
    'DisallowInContext',
    'YieldContext',
    'DecoratorContext',
    'AwaitContext',
    'DisallowConditionalTypesContext',
    'ThisNodeHasError',
    'JavaScriptFile',
    'ThisNodeOrAnySubNodesHasError',
    'HasAggregatedChildData',
    'PossiblyContainsDynamicImport',
    'PossiblyContainsImportMeta',
    'JSDoc',
    'Ambient',
    'InWithStatement',
    'JsonFile',
    'TypeCached',
    'Deprecated',
    'Unreachable',
    'ReachabilityCheckFlags',
    'ReachabilityAndEmitFlags',
    'ContextFlags',
    'TypeExcludesFlags',
    'PermanentlySetIncrementalFlags',
    'IdentifierHasExtendedUnicodeEscape',
    'IdentifierIsInJSDocNamespace',
  ]),
  ObjectFlags: new Set([
    'SingleSignatureType',
    'ContainsSpread',
    'ObjectRestType',
    'InstantiationExpressionType',
    'ObjectTypeKindMask',
    'IsClassInstanceClone',
    'IdenticalBaseTypeCalculated',
    'IdenticalBaseTypeExists',
    'IsGenericTypeComputed',
    'IsGenericObjectType',
    'IsGenericIndexType',
    'IsGenericType',
    'ContainsIntersections',
    'IsUnknownLikeUnionComputed',
    'IsUnknownLikeUnion',
    'IsNeverIntersectionComputed',
    'IsNeverIntersection',
    'IsConstrainedTypeVariable',
  ]),
};

// Code proven to see only bundled trees, with the reason. Each must import TypeScript directly rather than
// the swappable `ts` from compiler.ts, which the test also checks.
const bundledOnly: ReadonlyArray<{ prefix: string; reason: string }> = [
  {
    prefix: 'accessibility/template-braces.ts',
    reason: 'tokens come from the bundled ts.createScanner, never from a parsed tree',
  },
  {
    prefix: 'maintainability/',
    reason: 'maintainability parses every file with the bundled compiler and imports it directly',
  },
];
// Holds native values on purpose: its constants come from the native SDK, not from `ts`.
const nativeByDesign = ['performance/engine/native-checker.ts'];

const compilerImport = /shared\/analysis\/compiler\.js/;

function sourceFiles(directory: string): string[] {
  return fs.readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const full = path.join(directory, entry.name);
    if (entry.isDirectory()) return sourceFiles(full);
    return entry.name.endsWith('.ts') && !entry.name.endsWith('.d.ts') ? [full] : [];
  });
}

function isDeferred(node: ts.Node): boolean {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isFunctionLike(current) || ts.isClassStaticBlockDeclaration(current)) return true;
    const instanceProperty =
      ts.isPropertyDeclaration(current) &&
      !current.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword);
    if (instanceProperty) return true;
  }
  return false;
}

function isCompilerDependent(access: ts.PropertyAccessExpression): boolean {
  const owner = access.expression;
  if (!ts.isPropertyAccessExpression(owner) || !ts.isIdentifier(owner.expression) || owner.expression.text !== 'ts')
    return false;
  const enumName = owner.name.text;
  return enumName === 'SyntaxKind' || differingFlagMembers[enumName]?.has(access.name.text) === true;
}

function loadTimeUses(file: string): string[] {
  const text = fs.readFileSync(file, 'utf8');
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  const uses: string[] = [];
  (function visit(node: ts.Node): void {
    if (ts.isPropertyAccessExpression(node) && isCompilerDependent(node) && !isDeferred(node)) {
      const line = source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1;
      uses.push(`${node.getText(source)} at line ${line}`);
    }
    ts.forEachChild(node, visit);
  })(source);
  return uses;
}

test('no module builds a constant from SyntaxKind or a differing flag member when it loads', () => {
  const libraryRoot = path.join(packageRoot, 'lib');
  const offenders: string[] = [];
  for (const file of sourceFiles(libraryRoot)) {
    const relative = path.relative(libraryRoot, file).split(path.sep).join('/');
    if (nativeByDesign.includes(relative) || bundledOnly.some((entry) => relative.startsWith(entry.prefix))) continue;
    for (const use of loadTimeUses(file)) offenders.push(`lib/${relative}: ${use}`);
  }
  assert.deepEqual(offenders, [], 'Wrap these in syntaxKindSet/syntaxKindMap or read them inside a function');
});

test('bundled-only modules do not import the swappable compiler binding', () => {
  const libraryRoot = path.join(packageRoot, 'lib');
  const importers: string[] = [];
  for (const file of sourceFiles(libraryRoot)) {
    const relative = path.relative(libraryRoot, file).split(path.sep).join('/');
    if (!bundledOnly.some((entry) => relative.startsWith(entry.prefix))) continue;
    if (compilerImport.test(fs.readFileSync(file, 'utf8')) && loadTimeUses(file).length) importers.push(relative);
  }
  assert.deepEqual(importers, []);
});
