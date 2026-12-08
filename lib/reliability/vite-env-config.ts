// What a vite.config tells vite-env-missing-prefix about `import.meta.env`: the `envPrefix` list and
// the names `define` publishes. The config is parsed with bundled TypeScript, which native scans lack
// a parser for.
import bundled from 'typescript';
import type {
  Expression,
  Node,
  ObjectLiteralElementLike,
  PropertyAssignment,
  ShorthandPropertyAssignment,
} from 'typescript';

interface ViteEnvConfig {
  prefixes: string[];
  definedNames: Set<string>;
}

const defaultVitePrefix = 'VITE_';
const definedEnvMember = /^import\.meta\.env\.([\w$]+)$/;

function isSettingNamed(node: Node, name: string): node is PropertyAssignment | ShorthandPropertyAssignment {
  if (!bundled.isPropertyAssignment(node) && !bundled.isShorthandPropertyAssignment(node)) return false;
  const key = node.name;
  return (bundled.isIdentifier(key) || bundled.isStringLiteralLike(key)) && key.text === name;
}

function settingsNamed(source: Node, name: string): (PropertyAssignment | ShorthandPropertyAssignment)[] {
  const settings: (PropertyAssignment | ShorthandPropertyAssignment)[] = [];
  const visit = (node: Node): void => {
    if (isSettingNamed(node, name)) settings.push(node);
    bundled.forEachChild(node, visit);
  };
  visit(source);
  return settings;
}

// An `envPrefix` in a nested option object or inside `plugins` configures a plugin, not Vite.
function isViteSetting(setting: ObjectLiteralElementLike, scope: Node): boolean {
  let holder: Node = setting.parent;
  if (bundled.isObjectLiteralExpression(scope)) return holder === scope;
  while (bundled.isOuterExpression(holder.parent)) holder = holder.parent;
  if (bundled.isPropertyAssignment(holder.parent)) return false;
  return !bundled.findAncestor(setting.parent, (node) => isSettingNamed(node, 'plugins'));
}

// A spread after a known setting can replace it. A spread before an explicit setting cannot.
function hasLaterSpread(source: Node, setting: ObjectLiteralElementLike | undefined): boolean {
  return (
    bundled.isObjectLiteralExpression(source) &&
    source.properties.some(
      (property) => bundled.isSpreadAssignment(property) && (!setting || property.pos > setting.pos),
    )
  );
}

// The `envPrefix` the config sets: undefined when it is computed or set more than once.
function configuredPrefixes(source: Node): string[] | undefined {
  const settings = settingsNamed(source, 'envPrefix').filter((setting) => isViteSetting(setting, source));
  const [setting] = settings;
  if (hasLaterSpread(source, setting)) return;
  if (!setting) return [defaultVitePrefix];
  if (settings.length > 1 || !bundled.isPropertyAssignment(setting)) return;
  const value = bundled.skipOuterExpressions(setting.initializer);
  const items = bundled.isArrayLiteralExpression(value) ? [...value.elements] : [value];
  const literals = items.filter((item) => bundled.isStringLiteralLike(item));
  // Tauri documents `TAURI_ENV_*`; Vite matches the text as a plain prefix.
  return literals.length === items.length ? literals.map(({ text }) => text.replace(/\*$/, '')) : undefined;
}

// The `import.meta.env.NAME` keys of every `define` object: undefined when one is computed, spread or
// defines the whole `import.meta.env`, so any name may be published.
function definedEnvNames(source: Node): Set<string> | undefined {
  const settings = settingsNamed(source, 'define').filter((setting) => isViteSetting(setting, source));
  if (hasLaterSpread(source, settings.at(-1))) return;
  const effectiveSettings = bundled.isObjectLiteralExpression(source) ? settings.slice(-1) : settings;
  const names = new Set<string>();
  for (const setting of effectiveSettings) {
    if (!bundled.isPropertyAssignment(setting)) return;
    const value = bundled.skipOuterExpressions(setting.initializer);
    if (!bundled.isObjectLiteralExpression(value)) return;
    for (const entry of value.properties) {
      if (bundled.isShorthandPropertyAssignment(entry)) continue;
      if (!bundled.isPropertyAssignment(entry)) return;
      const key = entry.name;
      if (!bundled.isIdentifier(key) && !bundled.isStringLiteralLike(key)) return;
      const member = definedEnvMember.exec(key.text);
      if (member) names.add(member[1]);
      else if (key.text === 'import.meta.env') return;
    }
  }
  return names;
}

function isViteDefineConfig(source: bundled.SourceFile, callee: Expression): boolean {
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

function exportedConfigScope(source: bundled.SourceFile): Node | undefined {
  const assignment = source.statements.find(bundled.isExportAssignment);
  if (!assignment) return source;
  const expression = bundled.skipOuterExpressions(assignment.expression);
  const exported =
    bundled.isCallExpression(expression) &&
    expression.arguments.length === 1 &&
    isViteDefineConfig(source, bundled.skipOuterExpressions(expression.expression))
      ? bundled.skipOuterExpressions(expression.arguments[0])
      : expression;
  if (bundled.isObjectLiteralExpression(exported)) return exported;
  if (!bundled.isPropertyAccessExpression(exported) && !bundled.isElementAccessExpression(exported)) return source;
  const receiver = bundled.skipOuterExpressions(exported.expression);
  if (!bundled.isIdentifier(receiver)) return;
  const key = bundled.isPropertyAccessExpression(exported) ? exported.name : exported.argumentExpression;
  if (!bundled.isIdentifier(key) && !bundled.isStringLiteralLike(key)) return;
  if (bundled.isElementAccessExpression(exported) && !bundled.isStringLiteralLike(key)) return;

  const declaration = source.statements
    .filter(bundled.isVariableStatement)
    .filter(({ declarationList }) => declarationList.flags & bundled.NodeFlags.Const)
    .flatMap((statement) => statement.declarationList.declarations)
    .find(({ name }) => bundled.isIdentifier(name) && name.text === receiver.text);
  if (!declaration?.initializer) return;
  const options = bundled.skipOuterExpressions(declaration.initializer);
  if (!bundled.isObjectLiteralExpression(options)) return;
  if (
    options.properties.some(
      (property) => !bundled.isPropertyAssignment(property) || bundled.isComputedPropertyName(property.name),
    )
  )
    return;
  // Other uses of the object can change which value the exported property holds.
  const usedElsewhere = (node: Node): boolean =>
    (bundled.isIdentifier(node) && node.text === receiver.text && node !== declaration.name && node !== receiver) ||
    Boolean(bundled.forEachChild(node, (child) => usedElsewhere(child) || undefined));
  if (usedElsewhere(source)) return;
  const entries = options.properties.filter((property) => isSettingNamed(property, key.text));
  if (entries.length !== 1 || !bundled.isPropertyAssignment(entries[0])) return;
  const value = bundled.skipOuterExpressions(entries[0].initializer);
  if (bundled.isObjectLiteralExpression(value)) return value;
}

function readViteEnvConfig(config: string): ViteEnvConfig | undefined {
  const source = bundled.createSourceFile('vite.config.ts', config, bundled.ScriptTarget.Latest, true);
  const scope = exportedConfigScope(source);
  if (!scope) return;
  const prefixes = configuredPrefixes(scope);
  const definedNames = prefixes && definedEnvNames(scope);
  return definedNames && { prefixes, definedNames };
}

export { readViteEnvConfig };
