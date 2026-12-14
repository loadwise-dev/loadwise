import ts from 'typescript';
import type { CallExpression, Expression, Identifier, ImportClause, SourceFile, VariableDeclaration } from 'typescript';

export function isImportMetaUrl(expression: Expression): boolean {
  return (
    ts.isPropertyAccessExpression(expression) &&
    expression.name.text === 'url' &&
    ts.isMetaProperty(expression.expression) &&
    expression.expression.keywordToken === ts.SyntaxKind.ImportKeyword &&
    expression.expression.name.text === 'meta'
  );
}

const moduleNames = new Set(['node:module', 'module']);

function addImportedFactories(factories: Set<string>, clause: ImportClause): void {
  if (clause.isTypeOnly) return;
  if (clause.name) factories.add(clause.name.text + '.createRequire');
  const bindings = clause.namedBindings;
  if (!bindings) return;
  if (ts.isNamespaceImport(bindings)) {
    factories.add(bindings.name.text + '.createRequire');
    return;
  }
  for (const item of bindings.elements) {
    if (!item.isTypeOnly && (item.propertyName ?? item.name).text === 'createRequire') factories.add(item.name.text);
  }
}

function addRequiredFactories(
  factories: Set<string>,
  { name, initializer }: VariableDeclaration,
  shadowed: (name: Identifier) => boolean,
): void {
  if (!initializer || !ts.isCallExpression(initializer)) return;
  const { expression, arguments: args } = initializer;
  if (!ts.isIdentifier(expression) || expression.text !== 'require' || shadowed(expression)) return;
  if (args.length !== 1 || !ts.isStringLiteralLike(args[0]) || !moduleNames.has(args[0].text)) return;
  if (ts.isIdentifier(name)) factories.add(name.text + '.createRequire');
  if (!ts.isObjectBindingPattern(name)) return;
  for (const item of name.elements) {
    const key = item.propertyName ?? item.name;
    if (ts.isIdentifier(key) && key.text === 'createRequire' && ts.isIdentifier(item.name))
      factories.add(item.name.text);
  }
}

export function requireFactoryNames(source: SourceFile, shadowed?: (name: Identifier) => boolean): Set<string> {
  const factories = new Set<string>();
  if (!source.text.includes('createRequire')) return factories;
  for (const statement of source.statements) {
    if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier)) {
      if (statement.importClause && moduleNames.has(statement.moduleSpecifier.text))
        addImportedFactories(factories, statement.importClause);
    }
    if (!shadowed || !ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Const))
      continue;
    for (const declaration of statement.declarationList.declarations)
      addRequiredFactories(factories, declaration, shadowed);
  }
  return factories;
}

export function isRequireFactory(call: CallExpression, names: Set<string>): boolean {
  const callee = call.expression;
  if (ts.isIdentifier(callee)) return names.has(callee.text);
  return (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    names.has(callee.expression.text + '.' + callee.name.text)
  );
}

// A top-level ESM require created for this exact file has Node's ordinary relative resolution.
export function isFileRequireBinding(name: Identifier): boolean {
  const declaration = name.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.name !== name) return false;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || !(list.flags & ts.NodeFlags.Const) || !ts.isSourceFile(list.parent.parent))
    return false;
  const call = declaration.initializer;
  return (
    !!call &&
    ts.isCallExpression(call) &&
    call.arguments.length === 1 &&
    isImportMetaUrl(call.arguments[0]) &&
    isRequireFactory(call, requireFactoryNames(list.parent.parent))
  );
}
