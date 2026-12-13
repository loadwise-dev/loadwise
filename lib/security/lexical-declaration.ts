// Lexical lookup of the declaration an identifier refers to, so constants resolve through real scoping.
import { ts } from '../shared/analysis/compiler.js';
import type {
  ArrayBindingElement,
  BindingName,
  CatchClause,
  Expression,
  ForInStatement,
  ForOfStatement,
  ForStatement,
  Identifier,
  ModuleDeclaration,
  Node,
  SignatureDeclaration,
  Statement,
  VariableDeclarationList,
} from 'typescript';

type LexicalDeclaration = { kind: 'const'; initializer: Expression } | { kind: 'other' };

const OTHER: LexicalDeclaration = { kind: 'other' };

function bindingDeclaresName(name: BindingName, target: string): boolean {
  if (ts.isIdentifier(name)) return name.text === target;
  const elements: readonly ArrayBindingElement[] = name.elements;
  return elements.some((element) => !ts.isOmittedExpression(element) && bindingDeclaresName(element.name, target));
}

// Every lookup that reaches a function or the file asks for its `var` names, so each scope is walked
// once. The names depend only on the scope's own syntax, so a reused node keeps them.
const hoistedVarNamesByScope = new WeakMap<Node, ReadonlySet<string>>();

function addBindingNames(name: BindingName, names: Set<string>): void {
  if (ts.isIdentifier(name)) {
    names.add(name.text);
    return;
  }
  const elements: readonly ArrayBindingElement[] = name.elements;
  for (const element of elements) if (!ts.isOmittedExpression(element)) addBindingNames(element.name, names);
}

// `var` is function-scoped, so it can sit in a nested block; nested functions have their own scope.
function hoistedVarNames(root: Node): ReadonlySet<string> {
  const cached = hoistedVarNamesByScope.get(root);
  if (cached) return cached;
  const names = new Set<string>();
  (function visit(node: Node): void {
    if (node !== root && ts.isFunctionLike(node)) return;
    if (ts.isVariableDeclarationList(node) && !(node.flags & ts.NodeFlags.BlockScoped))
      for (const decl of node.declarations) addBindingNames(decl.name, names);
    ts.forEachChild(node, visit);
  })(root);
  hoistedVarNamesByScope.set(root, names);
  return names;
}

function declaresHoistedVar(root: Node, target: string): boolean {
  return hoistedVarNames(root).has(target);
}

function hasMergedNamespace(declaration: ModuleDeclaration): boolean {
  const container = declaration.parent;
  if (!ts.isSourceFile(container) && !ts.isModuleBlock(container) && !ts.isBlock(container)) return false;
  return container.statements.some(
    (stmt) =>
      stmt !== declaration &&
      ts.isModuleDeclaration(stmt) &&
      ts.isIdentifier(stmt.name) &&
      ts.isIdentifier(declaration.name) &&
      stmt.name.text === declaration.name.text,
  );
}

function declarationFromList(list: VariableDeclarationList, target: string): LexicalDeclaration | undefined {
  for (const decl of list.declarations) {
    if (!bindingDeclaresName(decl.name, target)) continue;
    const isConstBinding = list.flags & ts.NodeFlags.Const && ts.isIdentifier(decl.name) && decl.initializer;
    return isConstBinding && decl.initializer ? { kind: 'const', initializer: decl.initializer } : OTHER;
  }
  return undefined;
}

function declarationInFunction(fn: SignatureDeclaration, target: string): LexicalDeclaration | undefined {
  if (fn.parameters.some((param) => bindingDeclaresName(param.name, target))) return OTHER;
  if (ts.isFunctionExpression(fn) && fn.name && fn.name.text === target) return OTHER;
  if ('body' in fn && fn.body && declaresHoistedVar(fn.body, target)) return OTHER;
  return undefined;
}

function declarationInLoopHead(
  loop: ForStatement | ForOfStatement | ForInStatement,
  target: string,
): LexicalDeclaration | undefined {
  if (!loop.initializer || !ts.isVariableDeclarationList(loop.initializer)) return undefined;
  return declarationFromList(loop.initializer, target);
}

function declarationInStatement(stmt: Statement, target: string): LexicalDeclaration | undefined {
  if (ts.isFunctionDeclaration(stmt) && stmt.name?.text === target) return OTHER;
  if (ts.isImportEqualsDeclaration(stmt) && stmt.name.text === target) return OTHER;
  if (!ts.isVariableStatement(stmt)) return undefined;
  return declarationFromList(stmt.declarationList, target);
}

function declarationInScope(scope: Node, target: string): LexicalDeclaration | undefined {
  const statements = ts.isCaseBlock(scope)
    ? scope.clauses.flatMap((clause) => clause.statements)
    : scopeStatements(scope);
  for (const stmt of statements) {
    const found = declarationInStatement(stmt, target);
    if (found) return found;
  }
  if (ts.isSourceFile(scope) && declaresHoistedVar(scope, target)) return OTHER;
  // Merged namespaces share exported members across blocks, so an outer lookup could pick an unrelated binding.
  if (ts.isModuleBlock(scope) && hasMergedNamespace(scope.parent)) return OTHER;
  return undefined;
}

function scopeStatements(scope: Node): readonly Statement[] {
  if (ts.isBlock(scope) || ts.isModuleBlock(scope) || ts.isSourceFile(scope)) return scope.statements;
  return [];
}

function declarationInCatch(clause: CatchClause, target: string): LexicalDeclaration | undefined {
  const variable = clause.variableDeclaration;
  return variable && bindingDeclaresName(variable.name, target) ? OTHER : undefined;
}

function declarationAtNode(node: Node, target: string): LexicalDeclaration | undefined {
  if (ts.isFunctionLike(node)) return declarationInFunction(node, target);
  if (ts.isForStatement(node) || ts.isForOfStatement(node) || ts.isForInStatement(node)) {
    return declarationInLoopHead(node, target);
  }
  if (ts.isBlock(node) || ts.isModuleBlock(node) || ts.isSourceFile(node) || ts.isCaseBlock(node)) {
    return declarationInScope(node, target);
  }
  if (ts.isCatchClause(node)) return declarationInCatch(node, target);
  return undefined;
}

export function findLexicalDeclaration(identifier: Identifier): LexicalDeclaration | undefined {
  for (let current: Node | undefined = identifier.parent; current; current = current.parent) {
    const found = declarationAtNode(current, identifier.text);
    if (found) return found;
  }
  return undefined;
}

function declaresVar(list: Node | undefined, target: string): boolean {
  return (
    list !== undefined &&
    ts.isVariableDeclarationList(list) &&
    !(list.flags & ts.NodeFlags.BlockScoped) &&
    list.declarations.some((decl) => bindingDeclaresName(decl.name, target))
  );
}

// A `var` in a block or loop head belongs to the enclosing function, which finds it through the
// hoisted-var walk, so the block is not the binding's scope.
function hoistsOutOf(node: Node, target: string): boolean {
  if (ts.isForStatement(node) || ts.isForOfStatement(node) || ts.isForInStatement(node)) {
    return declaresVar(node.initializer, target);
  }
  const statements = ts.isCaseBlock(node)
    ? node.clauses.flatMap((clause) => clause.statements)
    : ts.isBlock(node)
      ? node.statements
      : [];
  return statements.some((stmt) => ts.isVariableStatement(stmt) && declaresVar(stmt.declarationList, target));
}

// The node whose scope owns the binding `identifier` names, so two identifiers of the same name refer
// to one binding exactly when they share it. Undefined for imports and globals.
export function bindingScopeOf(identifier: Identifier): Node | undefined {
  for (let current: Node | undefined = identifier.parent; current; current = current.parent) {
    if (declarationAtNode(current, identifier.text) && !hoistsOutOf(current, identifier.text)) return current;
  }
  return undefined;
}
