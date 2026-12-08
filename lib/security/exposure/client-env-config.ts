// client-env-secret-exposed in config objects the build ships to the browser whole: Nuxt's
// `runtimeConfig.public` in nuxt.config, every key of Nuxt's app.config, and the exported object of
// an Angular `src/environments/environment*.ts`. Only the key name is reported, never its value.
import { ts } from '../../performance/engine/compiler.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { isSecretEnvName } from './client-env.js';
import { projectDeclares } from './package-manifest.js';
import type { Expression, Node, ObjectLiteralExpression, PropertyAssignment, PropertyName } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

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
  ts.SyntaxKind.NumericLiteral,
  ts.SyntaxKind.ObjectLiteralExpression,
  ts.SyntaxKind.ArrayLiteralExpression,
  ts.SyntaxKind.ArrowFunction,
  ts.SyntaxKind.FunctionExpression,
]);

function keyName(name: PropertyName): string | undefined {
  return ts.isIdentifier(name) || ts.isStringLiteralLike(name) ? name.text : undefined;
}

// `stripeSecretKey` and `stripe-secret-key` read as `STRIPE_SECRET_KEY`.
function envStyleName(key: string): string {
  return key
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

function keyPathOf(property: PropertyAssignment): KeyPath | undefined {
  const keys: string[] = [];
  let current = property;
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

function isExportedConstant(root: ObjectLiteralExpression): boolean {
  const declaration = holderOf(root);
  if (!ts.isVariableDeclaration(declaration)) return false;
  const statement = declaration.parent.parent;
  return (
    ts.isVariableStatement(statement) &&
    ts.isSourceFile(statement.parent) &&
    (ts.getModifiers(statement) ?? []).some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  );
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
function holdsValue(initializer: Expression, emptyIsPlaceholder: boolean): boolean {
  const value = unwrapExpression(initializer);
  if (valuelessKinds.has(value.kind) || (ts.isIdentifier(value) && value.text === 'undefined')) return false;
  return emptyIsPlaceholder || !ts.isStringLiteralLike(value) || value.text.trim() !== '';
}

function checkConfigProperty(node: PropertyAssignment, context: SecurityRuleContext) {
  const key = keyName(node.name);
  if (key === undefined || !isSecretEnvName(envStyleName(key))) return;
  const fileName = context.sourceFile.fileName;
  if (!/(?:nuxt|app)\.config\.[cm]?[jt]s$|environment[\w.-]*\.ts$/.test(fileName)) return;
  const located = keyPathOf(node);
  const config = located && shippedConfig(located, fileName);
  if (!config || !holdsValue(node.initializer, config.emptyIsPlaceholder)) return;
  context.report(
    node,
    ruleId,
    `\`${key}\` is a secret-named key in ${config.where}, so anyone can read its value in the browser. Keep the secret in server-only config, and rotate it if it has shipped.`,
  );
}

export { checkConfigProperty };
