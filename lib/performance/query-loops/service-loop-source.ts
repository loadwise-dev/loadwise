import { ts } from '../../shared/analysis/compiler.js';
import { packageSchemaDelegates } from '../schema/prisma-owners.js';
import { declaredTypeNode, unchangedConstant, writtenBindings } from '../collections/collection-bindings.js';
import { outerExpression } from '../collections/repeated.js';
import { consumesPrismaQuery, isGeneratedPrismaFile } from '../orm/prisma.js';
import { hasInheritedSequelizeScopedRead } from '../models/index.js';
import { identifiersByName, singleUseConstSource } from '../request/phase5-ast.js';
import { resolveImportedBinding, staticMemberName, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import type {
  CallExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  SourceFile,
  PropertyDeclaration,
  ClassDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const prismaReads = new Set(['findUnique', 'findUniqueOrThrow', 'findFirst', 'findFirstOrThrow', 'findMany', 'count']);
const forwardedClient = /^(?:\.\.?\/)+generated\/prisma\/client(?:\.[cm]?[jt]s)?$/;
const maximumAliasDepth = 3;
const medusaTypeModules = new Set(['@medusajs/framework/types', '@medusajs/types']);

function immutableReceiver(expression: Expression, checker: CheckerAdapter): Expression {
  let value = ts.skipOuterExpressions(expression);
  for (let depth = 0; depth < maximumAliasDepth && ts.isIdentifier(value); depth++) {
    const constant = unchangedConstant(value, checker);
    if (!constant) break;
    value = ts.skipOuterExpressions(constant.binding.initializer);
  }
  return value;
}

// A source-only Medusa application may be missing its framework declarations, but the annotated
// receiver still names the SDK's internal service interface through its import.
function hasMedusaListAnnotation(access: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  const receiver = immutableReceiver(access.expression, checker);
  const name = ts.isPropertyAccessExpression(receiver) ? receiver.name : receiver;
  if (!ts.isIdentifier(name)) return false;
  const type = declaredTypeNode(checker.getSymbolAtLocation(name)?.valueDeclaration);
  if (!type || !ts.isTypeReferenceNode(type)) return false;
  const { typeName } = type;
  if (ts.isIdentifier(typeName)) {
    const binding = resolveImportedBinding(typeName, checker);
    return binding?.exported === 'IMedusaInternalService' && medusaTypeModules.has(binding.module);
  }
  if (typeName.right.text !== 'IMedusaInternalService') return false;
  const binding = resolveImportedBinding(typeName.left, checker);
  return binding?.exported === 'ModulesSdkTypes' && medusaTypeModules.has(binding.module);
}

function medusaUtility(expression: Expression, name: string, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(expression)) return false;
  const binding = resolveImportedBinding(expression, checker);
  return binding?.module === '@medusajs/framework/utils' && binding.exported === name;
}

function registeredEntity(owner: ClassDeclaration, field: PropertyDeclaration, checker: CheckerAdapter): boolean {
  const type = field.type;
  const entity = type && ts.isTypeReferenceNode(type) ? type.typeArguments?.[0] : undefined;
  if (!entity || !ts.isTypeReferenceNode(entity) || !ts.isIdentifier(entity.typeName)) return false;
  const infer = resolveImportedBinding(entity.typeName, checker);
  const query = entity.typeArguments?.[0];
  if (
    infer?.exported !== 'InferEntityType' ||
    !medusaTypeModules.has(infer.module) ||
    !query ||
    !ts.isTypeQueryNode(query) ||
    !ts.isIdentifier(query.exprName)
  )
    return false;
  const model = query.exprName.text;
  const base = owner.heritageClauses?.find((c) => c.token === ts.SyntaxKind.ExtendsKeyword)?.types[0]?.expression;
  if (!base || !ts.isCallExpression(base) || !base.arguments.length) return false;
  const factory = base.expression;
  if (
    !ts.isPropertyAccessExpression(factory) ||
    factory.name.text !== 'MedusaService' ||
    !medusaUtility(factory.expression, 'ModulesSdkUtils', checker)
  )
    return false;
  const arg = ts.skipOuterExpressions(base.arguments[0]);
  const models = ts.isIdentifier(arg) ? singleUseConstSource(arg, checker) : arg;
  return (
    !!models &&
    ts.isObjectLiteralExpression(models) &&
    models.properties.every(ts.isShorthandPropertyAssignment) &&
    models.properties.some((p) => ts.isShorthandPropertyAssignment(p) && p.name.text === model)
  );
}

type ServiceMember = PropertyAccessExpression | ElementAccessExpression;

function serviceMembers(owner: ClassDeclaration, name: string): ServiceMember[] {
  const members: ServiceMember[] = [];
  function visit(node: Node): void {
    if ((ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) && staticMemberName(node) === name)
      members.push(node);
    ts.forEachChild(node, visit);
  }
  visit(owner);
  return members;
}

// A service that escapes to an alias can have its list implementation replaced there.
function stableServiceUse(member: ServiceMember): boolean {
  const receiver = outerExpression(member);
  const use = receiver.parent;
  if ((!ts.isPropertyAccessExpression(use) && !ts.isElementAccessExpression(use)) || use.expression !== receiver)
    return member.expression.kind !== ts.SyntaxKind.ThisKeyword;
  const name = staticMemberName(use);
  if (name && name !== 'list') return true;
  const property = outerExpression(use);
  return !ts.isAssignmentTarget(property) && !ts.isDeleteExpression(property.parent);
}

function injectedField(owner: ClassDeclaration, field: PropertyDeclaration, checker: CheckerAdapter): boolean {
  if (field.initializer || !ts.isIdentifier(field.name)) return false;
  let injected = false;
  for (const member of serviceMembers(owner, field.name.text)) {
    if (!ts.isAssignmentTarget(member)) {
      if (!stableServiceUse(member)) return false;
      continue;
    }
    const write = member.parent;
    if (
      injected ||
      member.expression.kind !== ts.SyntaxKind.ThisKeyword ||
      !ts.isBinaryExpression(write) ||
      write.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
      !ts.isIdentifier(write.right)
    )
      return false;
    const binding = checker.getSymbolAtLocation(write.right);
    const source = binding?.valueDeclaration;
    if (!source || !ts.isBindingElement(source) || source.initializer || !ts.isObjectBindingPattern(source.parent))
      return false;
    // A renamed binding can make an unrelated dependency look like the registered service.
    if (source.dotDotDotToken || (source.propertyName && staticPropertyName(source.propertyName) !== field.name.text))
      return false;
    const param = source.parent.parent;
    if (
      !ts.isParameter(param) ||
      !ts.isConstructorDeclaration(param.parent) ||
      param.parent.parent !== owner ||
      write.parent.parent !== param.parent.body
    )
      return false;
    const writes = writtenBindings(param.parent, checker);
    if (writes.reassigned.has(binding) || writes.mutated.has(binding)) return false;
    injected = true;
  }
  return injected;
}

// An interface alone can describe an in-memory service. Require a matching model registration,
// constructor wiring and a framework transaction on the method that performs the lookup.
export function transactionalMedusaList(access: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  const receiver = access.expression;
  if (!ts.isPropertyAccessExpression(receiver) || receiver.expression.kind !== ts.SyntaxKind.ThisKeyword) return false;
  const field = checker.getSymbolAtLocation(receiver.name)?.valueDeclaration;
  if (!field || !ts.isPropertyDeclaration(field) || !ts.isClassDeclaration(field.parent)) return false;
  const method = ts.findAncestor(access, ts.isMethodDeclaration);
  if (!method || method.parent !== field.parent) return false;
  const transactional = ts
    .getDecorators(method)
    ?.some(
      ({ expression }) =>
        ts.isCallExpression(expression) && medusaUtility(expression.expression, 'InjectTransactionManager', checker),
    );
  return (
    !!transactional && registeredEntity(field.parent, field, checker) && injectedField(field.parent, field, checker)
  );
}

function importedClientFile(name: Identifier, checker: CheckerAdapter): SourceFile | undefined {
  const imported = checker.getSymbolAtLocation(name)?.declarations;
  if (imported?.length !== 1 || !ts.isImportSpecifier(imported[0])) return;
  const declaration = imported[0].parent.parent.parent;
  const target = checker.getSymbolAtLocation(declaration.moduleSpecifier)?.declarations;
  return target?.length === 1 && ts.isSourceFile(target[0]) ? target[0] : undefined;
}

function isGeneratedClientForwarder(file: SourceFile, checker: CheckerAdapter): boolean {
  if (isGeneratedPrismaFile(file)) return true;
  const [statement] = file.statements;
  if (
    file.statements.length !== 1 ||
    !ts.isExportDeclaration(statement) ||
    statement.isTypeOnly ||
    statement.exportClause ||
    !statement.moduleSpecifier ||
    !ts.isStringLiteral(statement.moduleSpecifier) ||
    !forwardedClient.test(statement.moduleSpecifier.text)
  ) {
    return false;
  }
  const target = checker.getSymbolAtLocation(statement.moduleSpecifier)?.declarations;
  return target?.length === 1 && ts.isSourceFile(target[0]) ? isGeneratedPrismaFile(target[0]) : true;
}

function declaredPrismaClient(expression: Expression, checker: CheckerAdapter): SourceFile | undefined {
  const receiver = immutableReceiver(expression, checker);
  const name = ts.isPropertyAccessExpression(receiver) ? receiver.name : receiver;
  if (!ts.isIdentifier(name)) return;
  const type = declaredTypeNode(checker.getSymbolAtLocation(name)?.valueDeclaration);
  if (!type || !ts.isTypeReferenceNode(type) || !ts.isIdentifier(type.typeName)) return;
  const imported = resolveImportedBinding(type.typeName, checker);
  if (imported?.exported !== 'PrismaClient') return;
  const clientFile = importedClientFile(type.typeName, checker);
  if (!clientFile) return;
  return imported.module === '@prisma/client' || isGeneratedClientForwarder(clientFile, checker)
    ? clientFile
    : undefined;
}

// In a source-only checkout a project wrapper can be resolved even when its generated Prisma
// types are absent. Identify the imported client and the declared schema delegate before
// counting an executed read from the helper.
function provenSourcePrismaRead(
  call: CallExpression,
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): boolean {
  if (!prismaReads.has(access.name.text) || !consumesPrismaQuery(call, checker)) return false;
  const delegate = immutableReceiver(access.expression, checker);
  if (!ts.isPropertyAccessExpression(delegate)) return false;
  const clientFile = declaredPrismaClient(delegate.expression, checker);
  return (
    !!clientFile &&
    !checker.getSymbolAtLocation(delegate.name) &&
    packageSchemaDelegates(clientFile.fileName).has(delegate.name.text)
  );
}

function isAwaitedFindOne(access: PropertyAccessExpression): boolean {
  const call = access.parent;
  return (
    access.name.text === 'findOne' &&
    ts.isCallExpression(call) &&
    call.expression === access &&
    ts.isAwaitExpression(call.parent)
  );
}

// Const prevents rebinding, but even other method calls on the scope can change its behavior.
function unmodifiedScope(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  const receiver = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(receiver)) return receiver;
  const constant = unchangedConstant(receiver, checker);
  if (!constant || !ts.isMethodDeclaration(constant.scope) || !constant.scope.body) return;
  const symbol = checker.getSymbolAtLocation(receiver);
  if (!symbol) return;
  const references = identifiersByName(constant.scope.body).get(receiver.text) ?? [];
  for (const reference of references) {
    if (reference === constant.binding.name || checker.getSymbolAtLocation(reference) !== symbol) continue;
    const member = reference.parent;
    if (!ts.isPropertyAccessExpression(member) || member.expression !== reference || !isAwaitedFindOne(member)) return;
  }
  return ts.skipOuterExpressions(constant.binding.initializer);
}

// This proves the method body when it runs on its declaring class. The caller must separately prove
// it is invoked on that class, since inherited calls can dispatch scope and findOne on a subclass.
function provenSourceSequelizeScopeRead(
  call: CallExpression,
  access: PropertyAccessExpression,
  checker: CheckerAdapter,
): boolean {
  if (!isAwaitedFindOne(access)) return false;
  const scope = unmodifiedScope(access.expression, checker);
  if (!scope || !ts.isCallExpression(scope) || !ts.isPropertyAccessExpression(scope.expression)) return false;
  const { expression: receiver, name } = scope.expression;
  if (receiver.kind !== ts.SyntaxKind.ThisKeyword || name.text !== 'scope') return false;
  const method = ts.findAncestor(scope, ts.isFunctionLike);
  return (
    !!method &&
    ts.isMethodDeclaration(method) &&
    ts.findAncestor(call, ts.isFunctionLike) === method &&
    (ts.getCombinedModifierFlags(method) & ts.ModifierFlags.Static) !== 0 &&
    ts.isClassDeclaration(method.parent) &&
    hasInheritedSequelizeScopedRead(method.parent, checker)
  );
}

export { hasMedusaListAnnotation, immutableReceiver, provenSourcePrismaRead, provenSourceSequelizeScopeRead };
