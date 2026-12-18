// Lexical lookups the JSON-cast check uses to resolve a name to its declaring scope without a type checker,
// so the check also works on a source file read in isolation.
import { ts } from '../shared/analysis/compiler.js';
import type { BindingName, Identifier, Node, Statement } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

function bindsName(name: BindingName, text: string): boolean {
  if (ts.isIdentifier(name)) return name.text === text;
  return name.elements.some((element) => !ts.isOmittedExpression(element) && bindsName(element.name, text));
}
// The innermost declaration `identifier` refers to in its file; undefined for a global.
function bindingOf(identifier: Identifier, checker?: CheckerAdapter): Node | undefined {
  // Boundary checks have a program. Use its index instead of scanning the same lexical scopes for every parse.
  if (checker) {
    const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
    if (!declaration || declaration.getSourceFile() !== identifier.getSourceFile()) return;
    return ts.findAncestor(declaration, ts.isImportDeclaration) ?? declaration;
  }
  for (let scope: Node | undefined = identifier.parent; scope; scope = scope.parent) {
    const declaration = bindingInScope(scope, identifier.text);
    if (declaration) return declaration;
  }
  return undefined;
}

function declarationBinding(declarations: readonly Node[], text: string): Node | undefined {
  return declarations.find(
    (declaration) =>
      (ts.isVariableDeclaration(declaration) || ts.isParameter(declaration)) && bindsName(declaration.name, text),
  );
}

// `var` declarations hoist to the enclosing function or file, whatever block they sit in.
function hoistedVarBinding(scope: Node, text: string): Node | undefined {
  let found: Node | undefined;
  const visit = (node: Node): void => {
    if (found || (node !== scope && ts.isFunctionLike(node))) return;
    if (ts.isVariableDeclarationList(node) && !(node.flags & ts.NodeFlags.BlockScoped)) {
      found = declarationBinding(node.declarations, text);
    }
    ts.forEachChild(node, visit);
  };
  visit(scope);
  return found;
}

function statementBinding(statement: Statement, text: string): Node | undefined {
  if (ts.isVariableStatement(statement)) return declarationBinding(statement.declarationList.declarations, text);
  if ((ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) && statement.name?.text === text) {
    return statement;
  }
  const clause = ts.isImportDeclaration(statement) ? statement.importClause : undefined;
  if (!clause) return undefined;
  const named = clause.namedBindings;
  const importsName =
    clause.name?.text === text ||
    (named && ts.isNamespaceImport(named)
      ? named.name.text === text
      : named?.elements.some((item) => item.name.text === text));
  return importsName ? statement : undefined;
}

function firstStatementBinding(statements: readonly Statement[], text: string): Node | undefined {
  for (const statement of statements) {
    const binding = statementBinding(statement, text);
    if (binding) return binding;
  }
  return undefined;
}

// The declaration that `text` binds to directly inside one lexical scope, if any.
function bindingInScope(scope: Node, text: string): Node | undefined {
  if (ts.isFunctionLike(scope)) {
    return declarationBinding(scope.parameters, text) ?? hoistedVarBinding(scope, text);
  }
  if (ts.isSourceFile(scope) || ts.isBlock(scope) || ts.isModuleBlock(scope)) {
    const own = firstStatementBinding(scope.statements, text);
    return own ?? (ts.isSourceFile(scope) ? hoistedVarBinding(scope, text) : undefined);
  }
  if (ts.isCaseBlock(scope))
    return firstStatementBinding(
      scope.clauses.flatMap((clause) => [...clause.statements]),
      text,
    );
  if (ts.isCatchClause(scope)) {
    return scope.variableDeclaration ? declarationBinding([scope.variableDeclaration], text) : undefined;
  }
  const isLoop = ts.isForStatement(scope) || ts.isForInStatement(scope) || ts.isForOfStatement(scope);
  const initializer = isLoop ? scope.initializer : undefined;
  if (!initializer || !ts.isVariableDeclarationList(initializer)) return undefined;
  return declarationBinding(initializer.declarations, text);
}

// Resolves `schema` to the innermost binding in scope at the reference, then accepts it only when it is
// `const schema = { ... }`, so a shadowing parameter or variable never borrows another scope's schema.
function constObjectNamed(identifier: Node): Node | undefined {
  if (!ts.isIdentifier(identifier)) return undefined;
  for (let scope: Node | undefined = identifier.parent; scope; scope = scope.parent) {
    const declaration = bindingInScope(scope, identifier.text);
    if (!declaration) continue;
    if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return undefined;
    const isConst = (declaration.parent.flags & ts.NodeFlags.Const) !== 0;
    return isConst && declaration.initializer ? ts.skipOuterExpressions(declaration.initializer) : undefined;
  }
  return undefined;
}

export { bindingOf, bindsName, constObjectNamed };
