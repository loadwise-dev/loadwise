import path from 'node:path';
import { ts } from '../../shared/analysis/compiler.js';
import { resolveImportedBinding, resolveRequiredModule } from '../../shared/analysis/ast-semantics.js';
import { isInstalled } from '../analysis/missing-packages.js';
import { declaredTypeOf, resolvedSymbol } from '../schema/ts-helpers.js';
import type { Expression, Node, PropertyAccessExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, ModuleBinding } from '../../shared/types.js';
import type { ModelFamily } from '../types/model-fallback.js';

// A driver client the project builds from an import of a package that is not installed: the package
// and the type name its own declarations would give the client.
interface ImportedClient {
  readonly packageName: string;
  readonly typeName: string;
}

// For each driver, the export names that build a client (by `new` or by a call) and the type names a
// declaration can annotate it with, each mapped to the client's type name. `*` is the whole module
// (`require('ioredis')`).
interface DriverExports {
  readonly constructed?: ReadonlyMap<string, string>;
  readonly called?: ReadonlyMap<string, string>;
  readonly declared: ReadonlyMap<string, string>;
}

// Prisma's package is installed in a project whose client is not generated yet, so unlike the
// drivers it is recognised whether or not it is installed. Only `prismaClientReceiver` reads it.
const PRISMA_PACKAGE = '@prisma/client';

const nodeRedisExports: DriverExports = {
  called: new Map([
    ['createClient', 'RedisClientType'],
    ['createCluster', 'RedisClusterType'],
  ]),
  declared: new Map([
    ['RedisClientType', 'RedisClientType'],
    ['RedisClusterType', 'RedisClusterType'],
  ]),
};
const driverExports: Readonly<Record<string, DriverExports>> = {
  pg: {
    constructed: new Map([
      ['Pool', 'Pool'],
      ['Client', 'Client'],
    ]),
    declared: new Map([
      ['Pool', 'Pool'],
      ['Client', 'Client'],
      ['PoolClient', 'PoolClient'],
    ]),
  },
  ioredis: {
    constructed: new Map([
      ['*', 'Redis'],
      ['default', 'Redis'],
      ['Redis', 'Redis'],
      ['Cluster', 'Cluster'],
    ]),
    declared: new Map([
      ['default', 'Redis'],
      ['Redis', 'Redis'],
      ['Cluster', 'Cluster'],
    ]),
  },
  redis: nodeRedisExports,
  '@redis/client': nodeRedisExports,
  knex: {
    called: new Map([
      ['*', 'Knex'],
      ['default', 'Knex'],
      ['knex', 'Knex'],
    ]),
    declared: new Map([['Knex', 'Knex']]),
  },
  kysely: { constructed: new Map([['Kysely', 'Kysely']]), declared: new Map([['Kysely', 'Kysely']]) },
  [PRISMA_PACKAGE]: {
    constructed: new Map([['PrismaClient', 'PrismaClient']]),
    declared: new Map([['PrismaClient', 'PrismaClient']]),
  },
};

// The members a Knex client starts a query with (calling the client itself, `knex('users')`, is the
// other way); Kysely reads start with `selectFrom`.
const CALLED_ROOT = '()';
const knexEntrySteps = new Set([CALLED_ROOT, 'select', 'from', 'table', 'first', 'where', 'count', 'distinct']);
const kyselyEntrySteps = new Set(['selectFrom']);
const MAX_ALIAS_HOPS = 4;

// Cached per checker, so per program run: an install between runs of a long-lived process (watch,
// LSP, MCP) is seen on the next run, as the per-run missing-packages set is.
const installedPackagesByChecker = new WeakMap<CheckerAdapter, Map<string, boolean>>();

function installedFrom(packageName: string, at: Node, checker: CheckerAdapter): boolean {
  let installedPackages = installedPackagesByChecker.get(checker);
  if (!installedPackages) {
    installedPackages = new Map();
    installedPackagesByChecker.set(checker, installedPackages);
  }
  const directory = path.dirname(at.getSourceFile().fileName);
  const key = directory + '\0' + packageName;
  let installed = installedPackages.get(key);
  if (installed === undefined) {
    installed = isInstalled(packageName, directory);
    installedPackages.set(key, installed);
  }
  return installed;
}

// The export a callee such as `Pool`, `pg.Pool`, `Redis.Cluster` or `require('knex')` names.
function calleeBinding(callee: Expression, checker: CheckerAdapter): ModuleBinding | undefined {
  const value = ts.skipOuterExpressions(callee);
  if (ts.isIdentifier(value)) return resolveImportedBinding(value, checker, { includeDefaultMembers: true });
  if (ts.isPropertyAccessExpression(value) && ts.isIdentifier(value.expression)) {
    const owner = resolveImportedBinding(value.expression, checker);
    if (owner && (owner.exported === '*' || owner.exported === 'default'))
      return { module: owner.module, exported: value.name.text };
    return;
  }
  return resolveRequiredModule(value, checker);
}

function clientOf(
  binding: ModuleBinding | undefined,
  kind: keyof DriverExports,
  at: Node,
  checker: CheckerAdapter,
): ImportedClient | undefined {
  if (!binding?.exported || !Object.hasOwn(driverExports, binding.module)) return;
  const typeName = driverExports[binding.module][kind]?.get(binding.exported);
  if (typeName === undefined) return;
  if (binding.module !== PRISMA_PACKAGE && installedFrom(binding.module, at, checker)) return;
  return { packageName: binding.module, typeName };
}

function isAnyAssertion(expression: Expression): boolean {
  for (let current = expression; ts.isAssertionExpression(current) || ts.isParenthesizedExpression(current);) {
    if (ts.isAssertionExpression(current) && current.type.kind === ts.SyntaxKind.AnyKeyword) return true;
    current = current.expression;
  }
  return false;
}

function clientOfInitializer(
  initializer: Expression,
  checker: CheckerAdapter,
  depth: number,
): ImportedClient | undefined {
  const value = ts.skipOuterExpressions(initializer);
  // `new PrismaClient() as any` (directly or through an alias) is the project widening a client whose
  // declarations may exist, so its untyped look is not evidence of a missing generated client.
  if (
    value !== initializer &&
    isAnyAssertion(initializer) &&
    clientOfInitializer(value, checker, depth)?.packageName === PRISMA_PACKAGE
  )
    return;
  if (ts.isNewExpression(value))
    return clientOf(calleeBinding(value.expression, checker), 'constructed', value, checker);
  if (ts.isCallExpression(value)) return clientOf(calleeBinding(value.expression, checker), 'called', value, checker);
  if (depth < MAX_ALIAS_HOPS && (ts.isIdentifier(value) || ts.isPropertyAccessExpression(value)))
    return clientOfName(value, checker, depth + 1);
}

function clientOfDeclaration(declaration: Node, checker: CheckerAdapter, depth: number): ImportedClient | undefined {
  const declaredType = declaredTypeOf(declaration);
  if (declaredType) {
    if (!ts.isTypeReferenceNode(declaredType) || !ts.isIdentifier(declaredType.typeName)) return;
    return clientOf(resolveImportedBinding(declaredType.typeName, checker), 'declared', declaredType, checker);
  }
  if (!ts.isVariableDeclaration(declaration) && !ts.isPropertyDeclaration(declaration)) return;
  if (!declaration.initializer) return;
  return clientOfInitializer(declaration.initializer, checker, depth);
}

// The client a name (`pool`, `this.redis`, an imported `db`) is declared or initialized as. An
// annotation naming an uninstalled type does not constrain assignments (the type is `any`), so a
// binding the file assigns to stays a client only while every assignment builds the same driver's
// client (`this.pool = new Pool()` in a constructor).
function clientOfName(name: Expression, checker: CheckerAdapter, depth: number): ImportedClient | undefined {
  const symbol = resolvedSymbol(name, checker);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (!declaration) return;
  const client = clientOfDeclaration(declaration, checker, depth);
  if (!client) return;
  const writes = writesOf(declaration, name.getSourceFile(), checker);
  if (!writes) return client;
  const keepsClient = (value: Expression | undefined) =>
    value !== undefined && clientOfInitializer(value, checker, depth)?.packageName === client.packageName;
  return writes.every(keepsClient) ? client : undefined;
}

// The values its file assigns to each variable and property (`pool = ...`, `this.redis = ...`),
// cached per checker and file; `undefined` stands for a write whose value is unknown (`+=`,
// destructuring, `++`).
type WrittenValues = WeakMap<Node, (Expression | undefined)[]>;
const writtenValuesByChecker = new WeakMap<CheckerAdapter, WeakMap<SourceFile, WrittenValues>>();

function assignedValue(target: Expression): Expression | undefined {
  const parent = target.parent;
  if (!ts.isBinaryExpression(parent) || parent.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  return parent.left === target ? parent.right : undefined;
}

function recordWrite(written: WrittenValues, declarations: readonly Node[], value: Expression | undefined): void {
  for (const declaration of declarations) {
    const values = written.get(declaration);
    if (values) values.push(value);
    else written.set(declaration, [value]);
  }
}

function collectWrittenValues(source: SourceFile, checker: CheckerAdapter): WrittenValues {
  const written: WrittenValues = new WeakMap();
  const pending: Node[] = [source];
  for (let node = pending.pop(); node; node = pending.pop()) {
    if ((ts.isIdentifier(node) || ts.isPropertyAccessExpression(node)) && ts.isAssignmentTarget(node)) {
      const target = ts.isPropertyAccessExpression(node) ? node.name : node;
      const symbol = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(target);
      recordWrite(written, symbol?.declarations ?? [], assignedValue(node));
    }
    ts.forEachChild(node, (child) => {
      pending.push(child);
    });
  }
  return written;
}

// Whether a property can only be written from its own class, so the declaring file shows every write.
function isWrittenOnlyInDeclaringFile(declaration: Node): boolean {
  if (!ts.isPropertyDeclaration(declaration)) return true;
  if (ts.isPrivateIdentifier(declaration.name)) return true;
  return (ts.getCombinedModifierFlags(declaration) & (ts.ModifierFlags.Readonly | ts.ModifierFlags.Private)) !== 0;
}

// The writes to `declaration` in its own file and, for a property other files can assign, in the file
// using it. A third file's write stays unseen, so such a property is a client only as far as these
// two files show.
function writesOf(
  declaration: Node,
  usingSource: SourceFile,
  checker: CheckerAdapter,
): (Expression | undefined)[] | undefined {
  const declaringSource = declaration.getSourceFile();
  const declaringWrites = writesInSource(declaration, declaringSource, checker);
  if (usingSource === declaringSource || isWrittenOnlyInDeclaringFile(declaration)) return declaringWrites;
  const usingWrites = writesInSource(declaration, usingSource, checker);
  if (!usingWrites) return declaringWrites;
  return declaringWrites ? [...declaringWrites, ...usingWrites] : usingWrites;
}

function writesInSource(
  declaration: Node,
  source: SourceFile,
  checker: CheckerAdapter,
): (Expression | undefined)[] | undefined {
  let writtenBySource = writtenValuesByChecker.get(checker);
  if (!writtenBySource) {
    writtenBySource = new WeakMap();
    writtenValuesByChecker.set(checker, writtenBySource);
  }
  let written = writtenBySource.get(source);
  if (!written) {
    written = collectWrittenValues(source, checker);
    writtenBySource.set(source, written);
  }
  return written.get(declaration);
}

// The driver client `node` names when the driver's package is not installed, so its type is
// unresolved. Reduced precision: the client is recognised from its construction or annotation and a
// verified import, never from its name.
function importedClient(node: Node, checker: CheckerAdapter): ImportedClient | undefined {
  if (!ts.isExpression(node)) return;
  const value = ts.skipOuterExpressions(node);
  if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) return;
  if (!(checker.getTypeAtLocation(value).flags & ts.TypeFlags.Any)) return;
  const client = clientOfName(value, checker, 0);
  return client?.packageName === PRISMA_PACKAGE ? undefined : client;
}

// True when `node` names a `PrismaClient` the source builds with `new PrismaClient()` or annotates
// from a verified `@prisma/client` import, directly or through a project module that re-exports
// it. Never recognised from the name alone.
function prismaClientReceiver(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isExpression(node)) return false;
  const value = ts.skipOuterExpressions(node);
  if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) return false;
  if (isReplaceableProperty(value, checker)) return false;
  return clientOfName(value, checker, 0)?.packageName === PRISMA_PACKAGE;
}

// A public, mutable, unannotated property: a file the analysis never reads could replace it with a
// lookalike object. `readonly`, `private`, `#private` and an explicit annotation (which a replacement
// must satisfy) make it safe to trust the initializer. Precision over recall.
function isReplaceableProperty(name: Expression, checker: CheckerAdapter): boolean {
  const symbol = resolvedSymbol(name, checker);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (!declaration || !ts.isPropertyDeclaration(declaration)) return false;
  return declaredTypeOf(declaration) === undefined && !isWrittenOnlyInDeclaringFile(declaration);
}

// `knex('users').where(...).first` or `db.selectFrom('users')...executeTakeFirst`: the query builder
// family whose uninstalled client the chain starts from.
function queryBuilderChainFamily(access: PropertyAccessExpression, checker: CheckerAdapter): ModelFamily | undefined {
  let entryStep = access.name.text;
  for (let current = ts.skipOuterExpressions(access.expression); ;) {
    const client = importedClient(current, checker);
    if (client?.packageName === 'knex') return knexEntrySteps.has(entryStep) ? 'knex' : undefined;
    if (client?.packageName === 'kysely') return kyselyEntrySteps.has(entryStep) ? 'kysely' : undefined;
    if (client) return;
    if (ts.isCallExpression(current)) entryStep = CALLED_ROOT;
    else if (ts.isPropertyAccessExpression(current)) entryStep = current.name.text;
    else return;
    current = ts.skipOuterExpressions(current.expression);
  }
}

export { importedClient, prismaClientReceiver, queryBuilderChainFamily };
