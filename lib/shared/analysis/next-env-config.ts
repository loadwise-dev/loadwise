import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { readBoundedFixText } from '../fix/read-fix-text.js';
import { nextConfigNames, owningDirectory, type Inventory } from '../system/next-env-dependencies.js';
import type { Expression, Identifier, ObjectLiteralExpression, SourceFile } from 'typescript';

const configLimit = 256 * 1024;
const sensitiveName = /secret|password|passwd|token|credential|private.?key|api.?key|database.?url|service.?role/i;
const reservedName = /^(?:NODE_.+|__.+|NEXT_RUNTIME$)/i;
const emptyKeys: ReadonlySet<string> = new Set<string>();

let inventory: Inventory | undefined;

function withNextEnvInventory<Result>(scan: () => Result, dependencies?: Set<string>): Result {
  if (inventory) return scan();
  inventory = { keys: new Map(), owners: new Map(), dependencies };
  try {
    return scan();
  } finally {
    inventory = undefined;
  }
}

function unwrap(expression: Expression): Expression {
  while (
    ts.isParenthesizedExpression(expression) ||
    ts.isAsExpression(expression) ||
    ts.isSatisfiesExpression(expression) ||
    ts.isTypeAssertionExpression(expression)
  )
    expression = expression.expression;
  return expression;
}

function configBindings(source: SourceFile) {
  const counts = new Map<string, number>();
  const constants = new Map<string, Expression | undefined>();
  let onlyProcessEnv = true;
  function visit(node: ts.Node): void {
    if (ts.isIdentifier(node)) {
      counts.set(node.text, (counts.get(node.text) ?? 0) + 1);
      if (node.text === 'process') {
        const member = node.parent;
        if (!ts.isPropertyAccessExpression(member) || member.expression !== node || member.name.text !== 'env')
          onlyProcessEnv = false;
      }
    }
    ts.forEachChild(node, visit);
  }
  visit(source);
  for (const statement of source.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    const list = statement.declarationList;
    for (const declaration of list.declarations) {
      if (!ts.isIdentifier(declaration.name)) continue;
      const name = declaration.name.text;
      const initializer = !constants.has(name) && list.flags & ts.NodeFlags.Const && declaration.initializer;
      constants.set(name, initializer ? unwrap(initializer) : undefined);
    }
  }
  return { counts, constants, onlyProcessEnv };
}

function importedDefault(source: SourceFile, identifier: Identifier, module: string): boolean {
  return source.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      !statement.importClause?.isTypeOnly &&
      statement.importClause?.name?.text === identifier.text &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      statement.moduleSpecifier.text === module,
  );
}

function exportsConfig(expression: Expression): boolean {
  return (
    ts.isPropertyAccessExpression(expression) &&
    ts.isIdentifier(expression.expression) &&
    expression.expression.text === 'module' &&
    expression.name.text === 'exports'
  );
}

function exportedObject(
  source: SourceFile,
  { counts, constants }: ReturnType<typeof configBindings>,
): ObjectLiteralExpression | undefined {
  const exports: Expression[] = [];
  for (const statement of source.statements) {
    if (ts.isExportAssignment(statement)) {
      if (!statement.isExportEquals) exports.push(statement.expression);
    } else if (ts.isExpressionStatement(statement) && ts.isBinaryExpression(statement.expression)) {
      const { left, right, operatorToken } = statement.expression;
      if (operatorToken.kind === ts.SyntaxKind.EqualsToken && exportsConfig(left) && counts.get('module') === 1)
        exports.push(right);
    }
  }
  if (exports.length !== 1) return;
  let value = unwrap(exports[0]);
  if (ts.isCallExpression(value) && ts.isIdentifier(value.expression) && value.arguments.length === 1) {
    const alias = value.expression;
    const factory = constants.get(alias.text);
    if (
      !factory ||
      !ts.isCallExpression(factory) ||
      !ts.isIdentifier(factory.expression) ||
      counts.get(alias.text) !== 2 ||
      counts.get(factory.expression.text) !== 2 ||
      !importedDefault(source, factory.expression, 'next-intl/plugin')
    )
      return;
    // The documented next-intl wrapper forwards the provided env object.
    value = unwrap(value.arguments[0]);
  }
  if (ts.isIdentifier(value)) {
    if (counts.get(value.text) !== 2) return;
    const initializer = constants.get(value.text);
    if (!initializer) return;
    value = initializer;
  }
  return ts.isObjectLiteralExpression(value) ? value : undefined;
}

function staticProperties(
  object: ObjectLiteralExpression,
): Map<string, (typeof object.properties)[number]> | undefined {
  const result = new Map<string, (typeof object.properties)[number]>();
  for (const property of object.properties) {
    const key = property.name;
    if (!key || (!ts.isIdentifier(key) && !ts.isStringLiteral(key)) || result.has(key.text)) return;
    result.set(key.text, property);
  }
  return result;
}

function configReadName(value: Expression): string | undefined {
  if (!ts.isPropertyAccessExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return;
  const receiver = value.expression;
  return receiver.name.text === 'env' && ts.isIdentifier(receiver.expression) && receiver.expression.text === 'process'
    ? value.name.text
    : undefined;
}

function publicValue(value: Expression, onlyProcessEnv: boolean): boolean {
  const candidate = unwrap(value);
  if (ts.isStringLiteralLike(candidate)) return true;
  if (!ts.isBinaryExpression(candidate) || !ts.isStringLiteralLike(unwrap(candidate.right))) return false;
  const operator = candidate.operatorToken.kind;
  if (operator !== ts.SyntaxKind.BarBarToken && operator !== ts.SyntaxKind.QuestionQuestionToken) return false;
  const name = configReadName(unwrap(candidate.left));
  return Boolean(name && !sensitiveName.test(name) && onlyProcessEnv);
}

function configuredKeys(directory: string, state?: Inventory): ReadonlySet<string> {
  const paths = nextConfigNames.map((name) => path.join(directory, name));
  for (const filename of paths) state?.dependencies?.add(filename);
  const existing = paths.filter((filename) => fs.lstatSync(filename, { throwIfNoEntry: false }));
  if (existing.length !== 1) return emptyKeys;
  const filename = existing[0];
  // Native Node TypeScript support determines whether Next will load .mts.
  if (filename.endsWith('.mts') || !fs.lstatSync(filename).isFile()) return emptyKeys;
  const text = readBoundedFixText(filename, configLimit);
  if (!text) return emptyKeys;
  const source = ts.createSourceFile(filename, text, ts.ScriptTarget.Latest, true);
  if (source.parseDiagnostics?.length) return emptyKeys;
  const bindings = configBindings(source);
  const config = exportedObject(source, bindings);
  const properties = config && staticProperties(config);
  if (!properties || properties.has('webpack') || properties.has('turbopack') || properties.has('__proto__'))
    return emptyKeys;
  const envProperty = properties.get('env');
  if (!envProperty || !ts.isPropertyAssignment(envProperty)) return emptyKeys;
  const env = unwrap(envProperty.initializer);
  const entries = ts.isObjectLiteralExpression(env) ? staticProperties(env) : undefined;
  const result = new Set<string>();
  for (const [key, entry] of entries ?? []) {
    if (reservedName.test(key) || sensitiveName.test(key)) continue;
    const value = ts.isPropertyAssignment(entry)
      ? entry.initializer
      : ts.isShorthandPropertyAssignment(entry)
        ? bindings.constants.get(entry.name.text)
        : undefined;
    if (value && publicValue(value, bindings.onlyProcessEnv)) result.add(key);
  }
  return result;
}

function nextPublishedEnvKeys(filename: string): ReadonlySet<string> {
  if (!path.isAbsolute(filename)) return emptyKeys;
  try {
    const owner = owningDirectory(path.dirname(filename), inventory);
    if (!owner) return emptyKeys;
    const cached = inventory?.keys.get(owner);
    if (cached) return cached;
    const keys = configuredKeys(owner, inventory);
    inventory?.keys.set(owner, keys);
    return keys;
  } catch {
    // An unreadable, unsupported, or concurrently replaced config is not proof of publication.
    return emptyKeys;
  }
}

export { nextConfigNames, nextPublishedEnvKeys, withNextEnvInventory };
