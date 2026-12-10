// client-env-secret-exposed: a secret-named environment variable read under a prefix the build
// inlines into the browser bundle (`process.env.NEXT_PUBLIC_*`, `import.meta.env.VITE_*`,
// `$env/static/public`). The prefix, not the code that reads it, decides the exposure, so the
// variable is public wherever it is read; only its name is reported, never a value.
import { ts } from '../../performance/engine/compiler.js';
import { isUnshadowedGlobal, staticMemberName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { noteOnce } from '../../shared/reporting/coverage-notes.js';
import { projectDeclares } from './package-manifest.js';
import { ngxEnvPrefixMatch } from './ngx-env-prefix.js';
import type { ElementAccessExpression, Expression, ImportSpecifier, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'client-env-secret-exposed';
// Next.js, Create React App and Expo inline these from `process.env`. Nuxt's `NUXT_PUBLIC_` only
// overrides declared public runtime config, so the prefix alone exposes nothing.
const expoPrefix = 'EXPO_PUBLIC_';
const processEnvPrefixes = ['NEXT_PUBLIC_', 'REACT_APP_', expoPrefix];
// The framework that inlines each `process.env` prefix. Vite replaces `process.env` with an empty
// object, so in a Vite package without that framework the read exposes nothing.
const processEnvFrameworks = new Map([
  ['NEXT_PUBLIC_', 'next'],
  ['REACT_APP_', 'react-scripts'],
  [expoPrefix, 'expo'],
]);
// Vite exposes `VITE_` on `import.meta.env`; Astro replaces it with `PUBLIC_`. SvelteKit keeps
// Vite's prefix there and uses `PUBLIC_` only for its `$env` modules.
const vitePrefix = 'VITE_';
const astroPrefix = 'PUBLIC_';
const importMetaEnvPrefixes = [vitePrefix, astroPrefix];
const svelteKitPublicModules = new Set(['$env/static/public', '$env/dynamic/public']);
const svelteKitPublicPrefix = 'PUBLIC_';
// @ngx-env/builder inlines its default `NG_APP_` prefix on both `process.env` and `import.meta.env`.
const ngxEnvPrefix = 'NG_APP_';
const allPublicPrefixes = [...processEnvPrefixes, ...importMetaEnvPrefixes, svelteKitPublicPrefix, ngxEnvPrefix];
// The secret word must end the name: `..._DISABLE_PASSWORD_LOGIN` is a flag, `..._PASSWORD` a value.
// Publishable, anon, public, site keys, DSNs and client ids end in other words and stay clean.
const secretNameEnding =
  /(?:^|_)(?:SECRET(?:_KEY|_TOKEN|_ACCESS_KEY|_ACCESS_TOKEN)?|PASSWORD|PASSWD|PRIVATE_KEY|SERVICE_ROLE(?:_KEY)?|SERVICE_ACCOUNT_KEY|DATABASE_URL)$/;

function isSecretEnvName(name: string) {
  return secretNameEnding.test(name);
}

function exposedPrefix(name: string, prefixes: readonly string[]) {
  return prefixes.find((prefix) => name.startsWith(prefix) && secretNameEnding.test(name.slice(prefix.length)));
}

function report(node: Node, name: string, prefix: string, context: SecurityRuleContext) {
  context.report(
    node,
    ruleId,
    `\`${name}\` is a secret-named variable with the browser-exposed \`${prefix}\` prefix, so the build inlines its value into the client bundle where anyone can read it. Keep the secret on the server under a name without the public prefix, and rotate it if it has shipped.`,
  );
}

function isDeclaredAmbient(declaration: Node) {
  return (
    declaration.getSourceFile().isDeclarationFile ||
    ts.findAncestor(
      declaration,
      (node) =>
        ts.canHaveModifiers(node) &&
        (ts.getModifiers(node) ?? []).some((modifier) => modifier.kind === ts.SyntaxKind.DeclareKeyword),
    ) !== undefined
  );
}

// The build replaces only the free `process`: a local `const process` or parameter shadows it, but
// `declare const process: ...` types the global without binding a new one.
function isGlobalProcess(node: Expression, checker: CheckerAdapter) {
  if (isUnshadowedGlobal(node, 'process', checker)) return true;
  if (!ts.isIdentifier(node) || node.text !== 'process') return false;
  const declarations = checker.getSymbolAtLocation(node)?.declarations ?? [];
  return declarations.every(isDeclaredAmbient);
}

function isProcessEnv(receiver: Expression, checker: CheckerAdapter) {
  if (!ts.isPropertyAccessExpression(receiver) || receiver.name.text !== 'env') return false;
  return isGlobalProcess(unwrapExpression(receiver.expression), checker);
}

function isImportMetaEnv(receiver: Expression) {
  if (!ts.isPropertyAccessExpression(receiver) || receiver.name.text !== 'env') return false;
  const meta = unwrapExpression(receiver.expression);
  return ts.isMetaProperty(meta) && meta.keywordToken === ts.SyntaxKind.ImportKeyword && meta.name.text === 'meta';
}

// `env` in `import { env } from '$env/dynamic/public'`.
function isSvelteKitPublicEnv(receiver: Expression, context: SecurityRuleContext) {
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = context.checker.getSymbolAtLocation(receiver)?.declarations?.[0];
  return declaration !== undefined && ts.isImportSpecifier(declaration) && importedFromSvelteKitPublic(declaration);
}

function importedFromSvelteKitPublic(specifier: ImportSpecifier) {
  const moduleSpecifier = specifier.parent.parent.parent.moduleSpecifier;
  return ts.isStringLiteral(moduleSpecifier) && svelteKitPublicModules.has(moduleSpecifier.text);
}

function prefixesFor(receiver: Expression, context: SecurityRuleContext) {
  if (isProcessEnv(receiver, context.checker)) return processEnvPrefixes;
  if (isImportMetaEnv(receiver)) return importMetaEnvPrefixes;
  return isSvelteKitPublicEnv(receiver, context) ? [svelteKitPublicPrefix] : undefined;
}

function checkEnvRead(node: PropertyAccessExpression | ElementAccessExpression, context: SecurityRuleContext) {
  // `process.env[name]` with a variable key names nothing the build can inline.
  const name = staticMemberName(node);
  if (name === undefined || !exposedPrefix(name, allPublicPrefixes)) return;
  const receiver = unwrapExpression(node.expression);
  if (name.startsWith(ngxEnvPrefix)) {
    const isEnv = isProcessEnv(receiver, context.checker) || isImportMetaEnv(receiver);
    const fileName = context.sourceFile.fileName;
    if (!isEnv || !projectDeclares(fileName, '@ngx-env/builder')) return;
    const match = ngxEnvPrefixMatch(fileName, name);
    if (match === 'matches') report(node, name, ngxEnvPrefix, context);
    if (match === 'unknown')
      noteOnce(
        `ngx-env-prefix:${fileName}`,
        `Note: Could not determine Angular client environment exposure in ${fileName} from the configured build prefix.`,
      );
    return;
  }
  const prefixes = prefixesFor(receiver, context);
  const prefix = prefixes && exposedPrefix(name, prefixes);
  if (!prefix) return;
  if (prefix === expoPrefix && !expoInlines(node)) return;
  if (prefixes === importMetaEnvPrefixes && !exposedByBuildTool(prefix, context)) return;
  if (prefixes === processEnvPrefixes && !inlinedOutsideVite(prefix, context)) return;
  report(node, name, prefix, context);
}

// babel-preset-expo inlines `process.env.EXPO_PUBLIC_X` and `process.env['EXPO_PUBLIC_X']`, but not a
// template key, which stays undefined in the app.
function expoInlines(node: PropertyAccessExpression | ElementAccessExpression) {
  if (ts.isPropertyAccessExpression(node)) return true;
  let key = node.argumentExpression;
  while (ts.isParenthesizedExpression(key)) key = key.expression;
  return ts.isStringLiteral(key);
}

function inlinedOutsideVite(prefix: string, context: SecurityRuleContext) {
  const fileName = context.sourceFile.fileName;
  const framework = processEnvFrameworks.get(prefix);
  return !projectDeclares(fileName, 'vite') || (framework !== undefined && projectDeclares(fileName, framework));
}

// Read only after a secret-named match, so ordinary env reads never touch package.json.
function exposedByBuildTool(prefix: string, context: SecurityRuleContext) {
  const isAstro = projectDeclares(context.sourceFile.fileName, 'astro');
  return prefix === (isAstro ? astroPrefix : vitePrefix);
}

// `import { PUBLIC_STRIPE_SECRET_KEY } from '$env/static/public'`.
function checkImportSpecifier(specifier: ImportSpecifier, context: SecurityRuleContext) {
  // `import type` is erased, so no value reaches the browser through it.
  if (specifier.isTypeOnly || specifier.parent.parent.isTypeOnly) return;
  if (!importedFromSvelteKitPublic(specifier)) return;
  const name = (specifier.propertyName ?? specifier.name).text;
  const prefix = exposedPrefix(name, [svelteKitPublicPrefix]);
  if (prefix) report(specifier, name, prefix, context);
}

export { checkEnvRead, checkImportSpecifier, isImportMetaEnv, isProcessEnv, isSecretEnvName };
