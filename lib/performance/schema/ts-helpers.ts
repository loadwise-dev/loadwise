import type { SchemaTable } from '../types/schema-model.js';
import { ts } from '../../shared/analysis/compiler.js';
import type {
  CallExpression,
  ClassDeclaration,
  Decorator,
  Expression,
  NamedDeclaration,
  Node,
  PropertyAssignment,
  SourceFile,
  TypeNode,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';
import { receiverFromModel } from '../analysis/package-types.js';
import type { DecoratorCall } from '../types/decorator-call.js';
import type { FileLocation } from '../types/source-position.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

// Watch rebuilds can reuse a declaration while changing its imported types.
export function schemaCache() {
  const programs = new WeakMap<CheckerAdapter, WeakMap<Node, SchemaTable | undefined>>();
  return (checker: CheckerAdapter) => {
    let tables = programs.get(checker);
    if (!tables) {
      tables = new WeakMap();
      programs.set(checker, tables);
    }
    return tables;
  };
}

// Following `const a = b` chains further than this means the value is not a plain declaration.
const maxAliasHops = 4;

const packageBySourceFile = new WeakMap<SourceFile, string | null>();
const NODE_MODULES_MARKER = '/node_modules/';

function packageOf(declaration: Node): string | undefined {
  const sourceFile = declaration.getSourceFile();
  const cached = packageBySourceFile.get(sourceFile);
  if (cached !== undefined) return cached ?? undefined;
  const filename = normalizeSlashes(sourceFile.fileName);
  const start = filename.lastIndexOf(NODE_MODULES_MARKER);
  let result: string | null = null;
  if (start >= 0) {
    const [scope, name] = filename.slice(start + NODE_MODULES_MARKER.length).split('/');
    result = scope.startsWith('@') ? scope + '/' + name : scope;
  }
  packageBySourceFile.set(sourceFile, result);
  return result ?? undefined;
}

function resolvedSymbol(node: Node, checker: CheckerAdapter): SymbolAdapter | undefined {
  const target = ts.isPropertyAccessExpression(node) ? node.name : node;
  let symbol = checker.getSymbolAtLocation(target);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  return symbol;
}

function symbolDeclarations(node: Node, checker: CheckerAdapter): readonly Node[] {
  return resolvedSymbol(node, checker)?.declarations ?? [];
}

// True when every declaration of the called name comes from one of the packages.
function declaredInPackage(node: Node, checker: CheckerAdapter, packages: readonly string[]): boolean {
  const declarations = symbolDeclarations(node, checker);
  if (declarations.length === 0) {
    if (!ts.isPropertyAccessExpression(node)) return false;
    return receiverFromModel(node, checker, packages);
  }
  return declarations.every((declaration: Node) => {
    const packageName = packageOf(declaration);
    return packageName !== undefined && packages.includes(packageName);
  });
}

function calleeName(call: CallExpression): string | undefined {
  const callee = call.expression;
  if (ts.isIdentifier(callee)) return callee.text;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
}

// The expression a name was initialized with, through `const alias = other` chains.
function initializerOf(node: Node, checker: CheckerAdapter): ClassDeclaration | Expression | undefined {
  let current = node;
  for (let hop = 0; hop < maxAliasHops; hop++) {
    const symbol = resolvedSymbol(current, checker);
    const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
    if (!declaration) return;
    if (ts.isClassDeclaration(declaration)) return declaration;
    if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
    if (!(declaration.parent.flags & ts.NodeFlags.Const)) return;
    const value = ts.skipOuterExpressions(declaration.initializer);
    if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) return value;
    current = value;
  }
}

function isNode(value: unknown): value is Node {
  return typeof value === 'object' && value !== null && 'kind' in value;
}

// The type annotation of a declaration that has one (variable, parameter, property, ...).
function declaredTypeOf(declaration: Node): TypeNode | undefined {
  if (!('type' in declaration) || !isNode(declaration.type)) return undefined;
  return ts.isTypeNode(declaration.type) ? declaration.type : undefined;
}

// The `= value` of a declaration that has one (variable, parameter, property, ...).
function declarationInitializer(declaration: Node): Expression | undefined {
  if (!('initializer' in declaration) || !isNode(declaration.initializer)) return undefined;
  return ts.isExpression(declaration.initializer) ? declaration.initializer : undefined;
}

function stringValue(node: Node | undefined): string | undefined {
  const value = node && ts.skipOuterExpressions(node);
  if (value && (ts.isStringLiteral(value) || ts.isNoSubstitutionTemplateLiteral(value))) return value.text;
}

function propertyName(property: NamedDeclaration): string | undefined {
  const name = property.name;
  if (name && (ts.isIdentifier(name) || ts.isStringLiteral(name) || ts.isNumericLiteral(name))) return name.text;
}

function objectProperty(object: Node | undefined, name: string): Expression | undefined {
  if (!object || !ts.isObjectLiteralExpression(object)) return;
  const property = object.properties.find(
    (candidate): candidate is PropertyAssignment =>
      ts.isPropertyAssignment(candidate) && propertyName(candidate) === name,
  );
  return property && ts.skipOuterExpressions(property.initializer);
}

function decoratorsOf(node: Node): readonly Decorator[] {
  return ts.canHaveDecorators(node) ? (ts.getDecorators(node) ?? []) : [];
}

// `@Index()` or `@Index` -> { name: 'Index', call, args }.
function decoratorCall(decorator: Decorator): DecoratorCall | undefined {
  const expression = decorator.expression;
  if (ts.isCallExpression(expression) && ts.isIdentifier(expression.expression)) {
    return {
      name: expression.expression.text,
      callee: expression.expression,
      call: expression,
      args: expression.arguments,
    };
  }
  if (ts.isIdentifier(expression)) return { name: expression.text, callee: expression, args: [] };
}

function location(node: Node): FileLocation {
  const file = node.getSourceFile();
  const { line, character } = file.getLineAndCharacterOfPosition(node.getStart(file));
  return { file: file.fileName, line: line + 1, column: character + 1 };
}

export {
  declaredTypeOf,
  declarationInitializer,
  packageOf,
  resolvedSymbol,
  symbolDeclarations,
  declaredInPackage,
  calleeName,
  initializerOf,
  stringValue,
  propertyName,
  objectProperty,
  decoratorsOf,
  decoratorCall,
  location,
};
