// client-env-secret-exposed in config objects the build ships to the browser whole: Nuxt's
// `runtimeConfig.public` in nuxt.config, every key of Nuxt's app.config, and the exported object of
// an Angular `src/environments/environment*.ts`. Only the key name is reported, never its value.
import { ts } from '../../performance/engine/compiler.js';
import { isUnshadowedGlobal, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { isSecretEnvName } from './client-env.js';
import { projectDeclares } from './package-manifest.js';
import type {
  BindingElement,
  Expression,
  Node,
  ObjectLiteralExpression,
  PropertyAssignment,
  PropertyName,
  ShorthandPropertyAssignment,
  SourceFile,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

type ConfigProperty = PropertyAssignment | ShorthandPropertyAssignment;

interface KeyPath {
  keys: string[];
  root: ObjectLiteralExpression;
}

interface ShippedConfig {
  where: string;
  // Nuxt fills an empty runtime config value from `NUXT_PUBLIC_*` at runtime; the other files ship as written.
  emptyIsPlaceholder: boolean;
}

const ruleId = 'client-env-secret-exposed';
const nuxtConfigFile = /(?:^|\/)nuxt\.config\.[cm]?[jt]s$/;
const nuxtAppConfigFile = /(?:^|\/)app\.config\.[cm]?[jt]s$/;
const angularEnvironmentFile = /(?:^|\/)src\/environments\/environment(?:\.[\w-]+)?\.ts$/;
const nuxtPublicConfig: ShippedConfig = {
  where: "Nuxt's `runtimeConfig.public`, which Nuxt serializes into every page it renders",
  emptyIsPlaceholder: true,
};
const nuxtAppConfig: ShippedConfig = {
  where: "Nuxt's app.config, which is bundled into the client",
  emptyIsPlaceholder: false,
};
const angularEnvironment: ShippedConfig = {
  where: 'an Angular environment file, which the build bundles into the client',
  emptyIsPlaceholder: false,
};
const valuelessKinds = new Set([
  ts.SyntaxKind.TrueKeyword,
  ts.SyntaxKind.FalseKeyword,
  ts.SyntaxKind.NullKeyword,
  ts.SyntaxKind.VoidExpression,
  ts.SyntaxKind.NumericLiteral,
  ts.SyntaxKind.ObjectLiteralExpression,
  ts.SyntaxKind.ArrayLiteralExpression,
  ts.SyntaxKind.ArrowFunction,
  ts.SyntaxKind.FunctionExpression,
]);

// `-1` and `+1` are numbers too.
function isSignedNumber(value: Expression): boolean {
  return (
    ts.isPrefixUnaryExpression(value) &&
    (value.operator === ts.SyntaxKind.MinusToken || value.operator === ts.SyntaxKind.PlusToken) &&
    ts.isNumericLiteral(unwrapExpression(value.operand))
  );
}

function keyName(name: PropertyName): string | undefined {
  return ts.isIdentifier(name) || ts.isStringLiteralLike(name) ? name.text : undefined;
}

// `stripeSecretKey` and `stripe-secret-key` read as `STRIPE_SECRET_KEY`, `clientIDSecret` as `CLIENT_ID_SECRET`.
function envStyleName(key: string): string {
  return key
    .replaceAll(/([A-Z]+)([A-Z][a-z])/g, '$1_$2')
    .replaceAll(/([a-z0-9])([A-Z])/g, '$1_$2')
    .replaceAll(/[-.]/g, '_')
    .toUpperCase();
}

// The object a property sits in, through `as const` and `satisfies` wrappers.
function holderOf(object: ObjectLiteralExpression): Node {
  let node: Node = object;
  while (ts.isOuterExpression(node.parent) && node.parent.expression === node) node = node.parent;
  return node.parent;
}

function keyPathOf(property: ConfigProperty): KeyPath | undefined {
  const keys: string[] = [];
  let current: ConfigProperty = property;
  for (;;) {
    const key = keyName(current.name);
    if (key === undefined) return;
    keys.unshift(key);
    const holder = holderOf(current.parent);
    if (!ts.isPropertyAssignment(holder)) return { keys, root: current.parent };
    current = holder;
  }
}

function isCallArgument(root: ObjectLiteralExpression, calleeName: string): boolean {
  const holder = holderOf(root);
  return ts.isCallExpression(holder) && ts.isIdentifier(holder.expression) && holder.expression.text === calleeName;
}

function isDefaultExport(root: ObjectLiteralExpression): boolean {
  return ts.isExportAssignment(holderOf(root));
}

// `export { environment }` and `export { environment as env }` export a constant declared without `export`.
function isListedExport(sourceFile: SourceFile, name: string): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isExportDeclaration(statement) &&
      !statement.isTypeOnly &&
      !statement.moduleSpecifier &&
      statement.exportClause !== undefined &&
      ts.isNamedExports(statement.exportClause) &&
      statement.exportClause.elements.some(
        (element) => !element.isTypeOnly && (element.propertyName ?? element.name).text === name,
      ),
  );
}

function isExportedConstant(root: ObjectLiteralExpression): boolean {
  const declaration = holderOf(root);
  if (!ts.isVariableDeclaration(declaration)) return false;
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isSourceFile(statement.parent)) return false;
  if ((ts.getModifiers(statement) ?? []).some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)) return true;
  return ts.isIdentifier(declaration.name) && isListedExport(statement.parent, declaration.name.text);
}

// `runtimeConfig.public.<key>`, at the top level or under an environment override such as `$production`.
function isPublicRuntimeKey(keys: readonly string[]): boolean {
  const start = keys.indexOf('runtimeConfig');
  const overrides = keys.slice(0, start);
  const atTop = overrides.every((key) => key.startsWith('$')) || (overrides.length === 2 && overrides[0] === '$env');
  return start >= 0 && atTop && keys[start + 1] === 'public' && keys.length > start + 2;
}

function shippedConfig(located: KeyPath, fileName: string): ShippedConfig | undefined {
  const file = normalizeSlashes(fileName);
  if (nuxtConfigFile.test(file)) {
    const isConfig = isCallArgument(located.root, 'defineNuxtConfig') || isDefaultExport(located.root);
    return isConfig && isPublicRuntimeKey(located.keys) && projectDeclares(fileName, 'nuxt')
      ? nuxtPublicConfig
      : undefined;
  }
  if (nuxtAppConfigFile.test(file)) {
    const isConfig = isCallArgument(located.root, 'defineAppConfig') || isDefaultExport(located.root);
    return isConfig && projectDeclares(fileName, 'nuxt') ? nuxtAppConfig : undefined;
  }
  if (angularEnvironmentFile.test(file) && isExportedConstant(located.root))
    return projectDeclares(fileName, '@angular/core') ? angularEnvironment : undefined;
}

// A key that names a section, a flag or a number holds no secret.
function holdsValue(initializer: Expression, emptyIsPlaceholder: boolean, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(initializer);
  if (valuelessKinds.has(value.kind) || isSignedNumber(value)) return false;
  if (isUnshadowedGlobal(value, 'undefined', checker)) return false;
  return emptyIsPlaceholder || !ts.isStringLiteralLike(value) || value.text.trim() !== '';
}

// An unrenamed const binding from an empty object necessarily uses its default when read.
function emptyObjectDefault(binding: BindingElement): Expression | undefined {
  const pattern = binding.parent;
  if (!ts.isObjectBindingPattern(pattern) || binding.propertyName || binding.dotDotDotToken) return;
  const variable = pattern.parent;
  if (!ts.isVariableDeclaration(variable) || !(variable.parent.flags & ts.NodeFlags.Const) || !variable.initializer)
    return;
  const source = unwrapExpression(variable.initializer);
  if (ts.isObjectLiteralExpression(source) && source.properties.length === 0) return binding.initializer;
}

// An import, parameter or other unresolved value still ships whatever it holds.
function shorthandHoldsValue(node: ShorthandPropertyAssignment, config: ShippedConfig, checker: CheckerAdapter) {
  const declaration = checker.getShorthandAssignmentValueSymbol(node)?.declarations?.[0];
  if (!declaration) return true;
  const initializer = ts.isBindingElement(declaration)
    ? emptyObjectDefault(declaration)
    : ts.isVariableDeclaration(declaration)
      ? declaration.initializer
      : undefined;
  return !initializer || holdsValue(initializer, config.emptyIsPlaceholder, checker);
}

function checkConfigProperty(node: ConfigProperty, context: SecurityRuleContext) {
  const key = keyName(node.name);
  if (key === undefined || !isSecretEnvName(envStyleName(key))) return;
  const fileName = context.sourceFile.fileName;
  if (!/(?:nuxt|app)\.config\.[cm]?[jt]s$|environment[\w.-]*\.ts$/.test(fileName)) return;
  const located = keyPathOf(node);
  const config = located && shippedConfig(located, fileName);
  if (!config) return;
  const hasValue = ts.isShorthandPropertyAssignment(node)
    ? shorthandHoldsValue(node, config, context.checker)
    : holdsValue(node.initializer, config.emptyIsPlaceholder, context.checker);
  if (!hasValue) return;
  context.report(
    node,
    ruleId,
    `\`${key}\` is a secret-named key in ${config.where}, so anyone can read its value in the browser. Keep the secret in server-only config, and rotate it if it has shipped.`,
  );
}

export { checkConfigProperty };
