// What a vite.config tells vite-env-missing-prefix about `import.meta.env`: the `envPrefix` list and
// the names `define` publishes. The config is parsed with bundled TypeScript, which native scans lack
// a parser for.
import bundled from 'typescript';
import type { Expression, Identifier, Node, ObjectLiteralElementLike, ObjectLiteralExpression } from 'typescript';

interface ViteEnvConfig {
  prefixes: string[];
  definedNames: Set<string>;
}

const defaultVitePrefix = 'VITE_';
const definedEnvMember = /^import\.meta\.env\.([\w$]+)$/;

function propertyName(property: ObjectLiteralElementLike): string | undefined {
  const key = property.name;
  if (key && (bundled.isIdentifier(key) || bundled.isStringLiteralLike(key))) return key.text;
  if (key && bundled.isComputedPropertyName(key)) {
    const expression = bundled.skipOuterExpressions(key.expression);
    if (bundled.isStringLiteralLike(expression)) return expression.text;
  }
}

// The last declaration wins. A spread or computed key later in the object can hide it.
function effectiveSetting(
  source: ObjectLiteralExpression,
  name: string,
): ObjectLiteralElementLike | 'unknown' | undefined {
  for (const property of source.properties.toReversed()) {
    if (bundled.isSpreadAssignment(property)) return 'unknown';
    const key = propertyName(property);
    if (key === name) return property;
    if (key === undefined && property.name && bundled.isComputedPropertyName(property.name)) return 'unknown';
  }
}

// The envPrefix the config sets. An accessor or computed value can publish a different prefix.
function configuredPrefixes(source: ObjectLiteralExpression): string[] | undefined {
  const setting = effectiveSetting(source, 'envPrefix');
  if (!setting) return [defaultVitePrefix];
  if (setting === 'unknown' || !bundled.isPropertyAssignment(setting)) return;
  const value = bundled.skipOuterExpressions(setting.initializer);
  const items = bundled.isArrayLiteralExpression(value) ? [...value.elements] : [value];
  const literals = items.filter((item) => bundled.isStringLiteralLike(item));
  // Tauri documents `TAURI_ENV_*`; Vite matches the text as a plain prefix.
  return literals.length === items.length ? literals.map(({ text }) => text.replace(/\*$/, '')) : undefined;
}

function isUndefinedReplacement(expression: Expression): boolean {
  const value = bundled.skipOuterExpressions(expression);
  if (bundled.isVoidExpression(value)) return true;
  // Vite interprets a string replacement as source code, not as a string value.
  if (bundled.isStringLiteralLike(value)) return value.text.trim() === 'undefined';
  if (!bundled.isIdentifier(value) || value.text !== 'undefined') return false;
  return !hasNameUse(
    value.getSourceFile(),
    'undefined',
    (identifier) =>
      identifier === value ||
      (bundled.isPropertyAssignment(identifier.parent) && identifier.parent.initializer === identifier),
  );
}

// The exact import.meta.env.NAME keys published by define. Other shapes leave the names unknown.
function definedEnvNames(source: ObjectLiteralExpression): Set<string> | undefined {
  const setting = effectiveSetting(source, 'define');
  const names = new Set<string>();
  if (!setting) return names;
  if (setting === 'unknown' || !bundled.isPropertyAssignment(setting)) return;
  const value = bundled.skipOuterExpressions(setting.initializer);
  if (!bundled.isObjectLiteralExpression(value)) return;
  for (const entry of value.properties) {
    if (bundled.isShorthandPropertyAssignment(entry)) continue;
    if (!bundled.isPropertyAssignment(entry)) return;
    const key = propertyName(entry);
    if (key === undefined) return;
    const member = definedEnvMember.exec(key);
    if (member) {
      if (isUndefinedReplacement(entry.initializer)) names.delete(member[1]);
      else names.add(member[1]);
    } else if (key === 'import.meta.env') return;
  }
  return names;
}

function isImportedDefineConfig(source: bundled.SourceFile, callee: Expression): boolean {
  const namespaceCall = bundled.isPropertyAccessExpression(callee) && callee.name.text === 'defineConfig';
  const imported = namespaceCall ? bundled.skipOuterExpressions(callee.expression) : callee;
  if (!bundled.isIdentifier(imported)) return false;
  return source.statements.some((statement) => {
    if (!bundled.isImportDeclaration(statement) || !bundled.isStringLiteral(statement.moduleSpecifier)) return false;
    const clause = statement.importClause;
    const bindings = clause?.namedBindings;
    if (statement.moduleSpecifier.text !== 'vite' || clause?.isTypeOnly || !bindings) return false;
    if (namespaceCall) return bundled.isNamespaceImport(bindings) && bindings.name.text === imported.text;
    return (
      bundled.isNamedImports(bindings) &&
      bindings.elements.some(
        (binding) =>
          !binding.isTypeOnly &&
          binding.name.text === imported.text &&
          (binding.propertyName ?? binding.name).text === 'defineConfig',
      )
    );
  });
}

function hasNameUse(node: Node, name: string, allowed: (identifier: Identifier) => boolean): boolean {
  return (
    (bundled.isIdentifier(node) && node.text === name && !allowed(node)) ||
    Boolean(bundled.forEachChild(node, (child) => hasNameUse(child, name, allowed) || undefined))
  );
}

function topLevelConstDeclarations(source: bundled.SourceFile) {
  return source.statements
    .filter(bundled.isVariableStatement)
    .filter(({ declarationList }) => declarationList.flags & bundled.NodeFlags.Const)
    .flatMap((statement) => statement.declarationList.declarations);
}

function requiresVite(node: Expression): boolean {
  return (
    bundled.isCallExpression(node) &&
    bundled.isIdentifier(node.expression) &&
    node.expression.text === 'require' &&
    node.arguments.length === 1 &&
    bundled.isStringLiteral(node.arguments[0]) &&
    node.arguments[0].text === 'vite'
  );
}

function isRequiredDefineConfig(source: bundled.SourceFile, callee: Expression): boolean {
  // Other direct require calls are ordinary imports. A local or aliased require is ambiguous.
  if (
    hasNameUse(
      source,
      'require',
      (identifier) => bundled.isCallExpression(identifier.parent) && identifier.parent.expression === identifier,
    )
  )
    return false;

  const namespaceCall = bundled.isPropertyAccessExpression(callee) && callee.name.text === 'defineConfig';
  const binding = namespaceCall ? bundled.skipOuterExpressions(callee.expression) : callee;
  if (namespaceCall && requiresVite(binding)) return true;
  if (!bundled.isIdentifier(binding)) return false;
  return topLevelConstDeclarations(source).some(({ name, initializer }) => {
    if (!initializer) return false;
    const value = bundled.skipOuterExpressions(initializer);
    if (namespaceCall) {
      return (
        bundled.isIdentifier(name) &&
        name.text === binding.text &&
        !hasNameUse(source, binding.text, (identifier) => identifier === name || identifier === binding) &&
        requiresVite(value)
      );
    }
    if (bundled.isObjectBindingPattern(name) && requiresVite(value)) {
      return name.elements.some((element) => {
        const key = element.propertyName ?? element.name;
        return (
          !element.initializer &&
          !element.dotDotDotToken &&
          bundled.isIdentifier(element.name) &&
          element.name.text === binding.text &&
          (bundled.isIdentifier(key) || bundled.isStringLiteralLike(key)) &&
          key.text === 'defineConfig'
        );
      });
    }
    return (
      bundled.isIdentifier(name) &&
      name.text === binding.text &&
      bundled.isPropertyAccessExpression(value) &&
      value.name.text === 'defineConfig' &&
      requiresVite(bundled.skipOuterExpressions(value.expression))
    );
  });
}

function commonJsExport(source: bundled.SourceFile): Expression | undefined {
  for (const statement of source.statements) {
    if (!bundled.isExpressionStatement(statement)) continue;
    const assignment = bundled.skipOuterExpressions(statement.expression);
    if (!bundled.isBinaryExpression(assignment) || assignment.operatorToken.kind !== bundled.SyntaxKind.EqualsToken)
      continue;
    const target = bundled.skipOuterExpressions(assignment.left);
    if (!bundled.isPropertyAccessExpression(target) || target.name.text !== 'exports') continue;
    const receiver = bundled.skipOuterExpressions(target.expression);
    if (!bundled.isIdentifier(receiver) || receiver.text !== 'module') continue;
    // A local module binding, alias or later mutation makes this assignment ambiguous.
    if (
      hasNameUse(source, 'module', (identifier) => identifier === receiver) ||
      hasNameUse(source, 'exports', (identifier) => identifier === target.name)
    )
      return;
    return assignment.right;
  }
}

function localConfigInitializer(source: bundled.SourceFile, receiver: Identifier): Expression | undefined {
  const declaration = topLevelConstDeclarations(source).find(
    ({ name }) => bundled.isIdentifier(name) && name.text === receiver.text,
  );
  if (
    !declaration?.initializer ||
    hasNameUse(source, receiver.text, (identifier) => identifier === declaration.name || identifier === receiver)
  )
    return;
  return bundled.skipOuterExpressions(declaration.initializer);
}

function exportedConfigScope(source: bundled.SourceFile): ObjectLiteralExpression | undefined {
  const assignment = source.statements.find(bundled.isExportAssignment);
  const config = assignment?.expression ?? commonJsExport(source);
  if (!config) return;
  const expression = bundled.skipOuterExpressions(config);
  const exported =
    bundled.isCallExpression(expression) &&
    expression.arguments.length === 1 &&
    (isImportedDefineConfig(source, bundled.skipOuterExpressions(expression.expression)) ||
      (!assignment && isRequiredDefineConfig(source, bundled.skipOuterExpressions(expression.expression))))
      ? bundled.skipOuterExpressions(expression.arguments[0])
      : expression;
  if (bundled.isObjectLiteralExpression(exported)) return exported;
  if (bundled.isIdentifier(exported)) {
    const initializer = localConfigInitializer(source, exported);
    if (initializer && bundled.isObjectLiteralExpression(initializer)) return initializer;
    return;
  }
  if (!bundled.isPropertyAccessExpression(exported) && !bundled.isElementAccessExpression(exported)) return;
  const receiver = bundled.skipOuterExpressions(exported.expression);
  if (!bundled.isIdentifier(receiver)) return;
  const key = bundled.isPropertyAccessExpression(exported) ? exported.name : exported.argumentExpression;
  if (!bundled.isIdentifier(key) && !bundled.isStringLiteralLike(key)) return;
  if (bundled.isElementAccessExpression(exported) && !bundled.isStringLiteralLike(key)) return;
  const options = localConfigInitializer(source, receiver);
  if (!options || !bundled.isObjectLiteralExpression(options)) return;
  const entry = effectiveSetting(options, key.text);
  if (!entry || entry === 'unknown' || !bundled.isPropertyAssignment(entry)) return;
  const value = bundled.skipOuterExpressions(entry.initializer);
  if (bundled.isObjectLiteralExpression(value)) return value;
}

function readViteEnvConfig(config: string): ViteEnvConfig | undefined {
  const source = bundled.createSourceFile('vite.config.ts', config, bundled.ScriptTarget.Latest, true);
  if (source.statements.length === 0) return { prefixes: [defaultVitePrefix], definedNames: new Set() };
  const scope = exportedConfigScope(source);
  if (!scope) return;
  const prefixes = configuredPrefixes(scope);
  const definedNames = prefixes && definedEnvNames(scope);
  return definedNames && { prefixes, definedNames };
}

export { readViteEnvConfig };
