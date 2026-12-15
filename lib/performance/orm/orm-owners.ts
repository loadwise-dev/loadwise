import { ts } from '../../shared/analysis/compiler.js';
import type { CallExpression, ClassLikeDeclaration, Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { packageNameOf } from '../../shared/system/text-helpers.js';

const mikroOrmOwners = new Set(['EntityManager', 'SqlEntityManager', 'EntityRepository', 'SqlEntityRepository']);
const mikroOrmManagers = new Set(['EntityManager', 'SqlEntityManager', 'MongoEntityManager']);
const typeormOwnerFamilies: ReadonlyMap<string, string> = new Map([
  ['Repository', 'TypeORM'],
  ['EntityManager', 'TypeORM EntityManager'],
  ['DataSource', 'TypeORM DataSource'],
  ['QueryRunner', 'TypeORM QueryRunner'],
  ['SelectQueryBuilder', 'TypeORM SelectQueryBuilder'],
]);
// TypeORM and forks published under a scope, such as @n8n/typeorm; @nestjs/typeorm only wires
// TypeORM into Nest.
const typeormPackage = /^(?:@[^/]+\/)?typeorm$/;
const mikroOrmPackage = /^(?:@mikro-orm\/.+|@medusajs\/framework\/mikro-orm(?:\/.+)?)$/;
const MAX_HERITAGE_DEPTH = 4;

function isTypeormPackage(name: string | undefined): boolean {
  return !!name && name !== '@nestjs/typeorm' && typeormPackage.test(name);
}

function namespaceMember(name: Node): { namespace: Node; member: Node } | undefined {
  if (ts.isQualifiedName(name)) return { namespace: name.left, member: name.right };
  if (ts.isPropertyAccessExpression(name)) return { namespace: name.expression, member: name.name };
}

function importSpecifierName(
  name: Node,
  checker: CheckerAdapter,
  matchesModule: (specifier: string) => boolean,
): string | undefined {
  if (ts.isIdentifier(name)) {
    const declaration = checker.getSymbolAtLocation(name)?.declarations?.[0];
    if (!declaration || !ts.isImportSpecifier(declaration)) return;
    const specifier = declaration.parent.parent.parent.moduleSpecifier;
    if (ts.isStringLiteral(specifier) && matchesModule(specifier.text))
      return (declaration.propertyName ?? declaration.name).text;
    return;
  }
  // `Mikro.EntityManager` through `import * as Mikro from '@mikro-orm/core'`.
  const qualified = namespaceMember(name);
  if (!qualified || !ts.isIdentifier(qualified.namespace) || !ts.isIdentifier(qualified.member)) return;
  const declaration = checker.getSymbolAtLocation(qualified.namespace)?.declarations?.[0];
  if (!declaration || !ts.isNamespaceImport(declaration)) return;
  const specifier = declaration.parent.parent.moduleSpecifier;
  if (ts.isStringLiteral(specifier) && matchesModule(specifier.text)) return qualified.member.text;
}

// The exported name an identifier imports from TypeORM, whether or not the package's types are
// installed.
function typeormImportOf(identifier: Identifier, checker: CheckerAdapter): string | undefined {
  return importSpecifierName(identifier, checker, (text) => isTypeormPackage(packageNameOf(text)));
}

function extendedClass(declaration: ClassLikeDeclaration | undefined): Expression | undefined {
  return declaration?.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0]
    ?.expression;
}

// `Repository` imported from TypeORM, or a project class such as `class UserRepository extends
// Repository<User>`.
function classPackageOwner(
  name: Node | undefined,
  checker: CheckerAdapter,
  resolveImport: (name: Node, checker: CheckerAdapter) => string | undefined,
  depth = 0,
): string | undefined {
  if (depth > MAX_HERITAGE_DEPTH || !name) return;
  const imported = resolveImport(name, checker);
  if (imported) return imported;
  if (!ts.isIdentifier(name)) return;
  let symbol = checker.getSymbolAtLocation(name);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  // A local `type Manager = SqlEntityManager` names the same owner.
  const aliased = symbol?.declarations?.find(ts.isTypeAliasDeclaration)?.type;
  if (aliased && ts.isTypeReferenceNode(aliased))
    return classPackageOwner(aliased.typeName, checker, resolveImport, depth + 1);
  return classPackageOwner(
    extendedClass(symbol?.declarations?.find(ts.isClassDeclaration)),
    checker,
    resolveImport,
    depth + 1,
  );
}

function enclosingClass(node: Node): ClassLikeDeclaration | undefined {
  for (let current = node.parent; current; current = current.parent) {
    if (ts.isClassLike(current)) return current;
    if (ts.isFunctionLike(current) && !ts.isArrowFunction(current) && !ts.isClassLike(current.parent)) return;
  }
}

// `getActiveManager<SqlEntityManager>(ctx)` declared to return its type parameter returns the
// manager its type argument names; an unresolved, unannotated, `any` or `List<T>` return proves
// nothing.
function returnsTypeArgument(call: CallExpression, checker: CheckerAdapter): boolean {
  const declaration = checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !ts.isFunctionLike(declaration) || !declaration.type) return false;
  const returned = declaration.type;
  const typeParameter = declaration.typeParameters?.[0];
  return (
    !!typeParameter &&
    ts.isTypeReferenceNode(returned) &&
    ts.isIdentifier(returned.typeName) &&
    returned.typeName.text === typeParameter.name.text
  );
}

function declaredTypeNode(receiver: Expression, checker: CheckerAdapter): Node | undefined {
  const value = ts.skipOuterExpressions(receiver);
  const name = ts.isPropertyAccessExpression(value) ? value.name : value;
  if (!ts.isIdentifier(name)) return;
  const declaration = checker.getSymbolAtLocation(name)?.valueDeclaration;
  if (
    declaration &&
    (ts.isParameter(declaration) || ts.isPropertyDeclaration(declaration) || ts.isVariableDeclaration(declaration)) &&
    declaration.type
  ) {
    return declaration.type;
  }
  if (declaration && ts.isVariableDeclaration(declaration) && declaration.initializer) {
    const initializer = ts.skipOuterExpressions(declaration.initializer);
    if (
      ts.isCallExpression(initializer) &&
      initializer.typeArguments?.length === 1 &&
      returnsTypeArgument(initializer, checker)
    ) {
      return initializer.typeArguments[0];
    }
  }
}

// Without TypeORM's types a method call resolves to nothing, but the receiver's declared type, such
// as an injected `Repository<User>` or `this` inside a class extending it, still names its owner.
function declaredTypeormOwner(receiver: Expression, checker: CheckerAdapter): string | undefined {
  const value = ts.skipOuterExpressions(receiver);
  const resolve = (name: Node, adapter: CheckerAdapter) => {
    const imported = importSpecifierName(name, adapter, (text) => isTypeormPackage(packageNameOf(text)));
    return imported ? typeormOwnerFamilies.get(imported) : undefined;
  };
  if (value.kind === ts.SyntaxKind.ThisKeyword)
    return classPackageOwner(extendedClass(enclosingClass(value)), checker, resolve);
  const type = declaredTypeNode(value, checker);
  if (type && ts.isTypeReferenceNode(type)) return classPackageOwner(type.typeName, checker, resolve);
}

// Without MikroORM's types (such as in a source-only monorepo), a variable typed or initialized
// with `EntityManager` / `SqlEntityManager` from `@mikro-orm/*` or `@medusajs/framework/mikro-orm/*`
// still names MikroORM as its owner.
function declaredMikroOrmReceiverName(
  receiver: Expression,
  checker: CheckerAdapter,
  allowed: ReadonlySet<string> = mikroOrmOwners,
): string | undefined {
  const value = ts.skipOuterExpressions(receiver);
  const resolve = (name: Node, adapter: CheckerAdapter) => {
    const imported = importSpecifierName(name, adapter, (text) => mikroOrmPackage.test(text));
    return imported && allowed.has(imported) ? imported : undefined;
  };
  if (value.kind === ts.SyntaxKind.ThisKeyword)
    return classPackageOwner(extendedClass(enclosingClass(value)), checker, resolve);
  const type = declaredTypeNode(value, checker);
  if (type && ts.isTypeReferenceNode(type)) return classPackageOwner(type.typeName, checker, resolve);
}

function declaredMikroOrmOwner(
  receiver: Expression,
  checker: CheckerAdapter,
  allowed: ReadonlySet<string> = mikroOrmOwners,
): string | undefined {
  if (declaredMikroOrmReceiverName(receiver, checker, allowed)) return 'MikroORM';
}

interface PackageOwnerRule {
  readonly packagePrefix: string;
  readonly families: ReadonlyMap<string, string>;
}

// The declaring class name decides the family, but only inside the package that ships it.
const packageOwnerRules: readonly PackageOwnerRule[] = [
  { packagePrefix: 'sequelize/', families: new Map([['Model', 'Sequelize']]) },
  {
    packagePrefix: '@sequelize/core/',
    families: new Map([
      ['Model', 'Sequelize'],
      ['ModelTypeScript', 'Sequelize'],
    ]),
  },
  {
    packagePrefix: 'mongoose/',
    families: new Map([
      ['Model', 'Mongoose Model'],
      ['Query', 'Mongoose Query'],
      ['Document', 'Mongoose Document'],
    ]),
  },
  {
    packagePrefix: 'knex/',
    families: new Map([
      ['QueryInterface', 'Knex'],
      ['QueryBuilder', 'Knex'],
    ]),
  },
  {
    packagePrefix: 'kysely/',
    families: new Map([
      ['SelectQueryBuilder', 'Kysely'],
      ['QueryCreator', 'Kysely'],
      ['InsertQueryBuilder', 'Kysely'],
      ['UpdateQueryBuilder', 'Kysely'],
      ['DeleteQueryBuilder', 'Kysely'],
    ]),
  },
  {
    packagePrefix: 'objection/',
    families: new Map([
      ['Model', 'Objection'],
      ['QueryBuilder', 'Objection'],
    ]),
  },
  {
    packagePrefix: 'mongodb/',
    families: new Map([
      ['Collection', 'MongoDB'],
      ['AbstractCursor', 'MongoDB'],
      ['FindCursor', 'MongoDB'],
      ['AggregationCursor', 'MongoDB'],
    ]),
  },
  // Promise and callback connections, pools and the base classes newer typings declare the methods on.
  {
    packagePrefix: 'mysql2/',
    families: new Map(
      ['Connection', 'Pool', 'PoolConnection', 'PoolNamespace', 'QueryableBase', 'ExecutableBase'].map(
        (name): [string, string] => [name, 'mysql2'],
      ),
    ),
  },
  {
    packagePrefix: '@mikro-orm/',
    families: new Map(Array.from(mikroOrmOwners, (name): [string, string] => [name, 'MikroORM'])),
  },
  { packagePrefix: 'payload/', families: new Map([['BasePayload', 'Payload']]) },
];

function declaredOwner(declaration: Node): string | undefined {
  const owner = declaration.parent;
  if ((!ts.isClassDeclaration(owner) && !ts.isInterfaceDeclaration(owner)) || !owner.name) return;
  const file = declaration.getSourceFile();
  if (!file.isDeclarationFile) return;
  const segments = normalizeSlashes(file.fileName).split('/node_modules/');
  if (segments.length < 2) return;
  const packagePath = segments[segments.length - 1];
  if (isTypeormPackage(packageNameOf(packagePath))) {
    const typeormFamily = typeormOwnerFamilies.get(owner.name.text);
    if (typeormFamily) return typeormFamily;
  }
  const rule = packageOwnerRules.find((candidate) => packagePath.startsWith(candidate.packagePrefix));
  return rule?.families.get(owner.name.text);
}

function symbolOwner(symbol: SymbolAdapter | undefined) {
  const declarations = symbol?.declarations;
  if (!declarations?.length) return;
  const owner = declaredOwner(declarations[0]);
  if (owner && declarations.every((declaration) => declaredOwner(declaration) === owner)) return owner;
}

function methodOwner(name: Node, checker: CheckerAdapter) {
  return symbolOwner(checker.getSymbolAtLocation(name));
}

// TypeORM `manager.find(Item, options)` names the entity before the options.
function listOptionsArgument(call: CallExpression, member: Node, checker: CheckerAdapter): Expression | undefined {
  return call.arguments[methodOwner(member, checker) === 'TypeORM EntityManager' ? 1 : 0];
}

// Whether the receiver is declared as a MikroORM EntityManager rather than a repository, without MikroORM's types.
function declaredMikroOrmManager(receiver: Expression, checker: CheckerAdapter): boolean {
  return declaredMikroOrmOwner(receiver, checker, mikroOrmManagers) === 'MikroORM';
}

export {
  declaredMikroOrmManager,
  declaredMikroOrmOwner,
  declaredMikroOrmReceiverName,
  declaredTypeormOwner,
  isTypeormPackage,
  listOptionsArgument,
  methodOwner,
  symbolOwner,
  typeormImportOf,
};
