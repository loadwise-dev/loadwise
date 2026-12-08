// vite-env-missing-prefix and expo-env-missing-prefix: an env variable the build never puts in the
// bundle, so the read is always undefined. Vite fills `import.meta.env` with `VITE_` (or `envPrefix`)
// variables plus its built-ins, in client and SSR code alike; Expo's Babel preset inlines only
// `process.env.EXPO_PUBLIC_*` and its own `EXPO_*` built-ins into the app.
import path from 'node:path';
import bundled from 'typescript';
import { ts } from '../performance/engine/compiler.js';
import { staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import { declaredRange, nearestManifestAnswer } from '../security/exposure/package-manifest.js';
import { isImportMetaEnv, isProcessEnv } from '../security/exposure/client-env.js';
import { walkNodes } from './walk.js';
import { findingAt, isAssignmentOperator, isIgnoredSource } from './source-helpers.js';
import type { Expression, Node, ObjectLiteralElementLike, SourceFile } from 'typescript';
import type { Manifest } from '../security/exposure/package-manifest.js';
import type { CheckerAdapter, Finding } from '../shared/types.js';

interface EnvRead {
  name: string;
  at: Node;
}

interface Project {
  directory: string;
  manifest: Manifest;
}

const configLimit = 256 * 1024;
// Tool configs such as vite.config.ts and app.config.ts run in Node, not in the bundle.
const configFile = /\.config\.[cm]?[jt]s$/;
const viteConfigNames = ['vite.config.ts', 'vite.config.mts', 'vite.config.js', 'vite.config.mjs', 'vite.config.cjs'];
const defaultVitePrefix = 'VITE_';
// Vite's own keys, Vitest's test flags, @vitejs/plugin-legacy's flag and Storybook's prefix.
const viteBuiltInName = /^(?:MODE|DEV|PROD|SSR|BASE_URL|LEGACY|VITEST(?:_.*)?|STORYBOOK_.*)$/;
// Frameworks that serve `import.meta.env` themselves or add their own prefix to it.
const viteEnvFrameworks = [
  'astro',
  'nuxt',
  '@builder.io/qwik',
  '@qwik.dev/core',
  '@solidjs/start',
  'vinxi',
  'waku',
  'electron-vite',
  'vike',
  'vite-plugin-ssr',
];
// Plugins that copy more variables onto `import.meta.env` or `process.env`.
const envInjectingDependency = /^(?:@[\w.-]+\/)?(?:vite-plugin|unplugin|babel-plugin)-[\w-]*env|import-meta-env/i;
// A config that defines the whole `import.meta.env` object can publish any name.
const wholeEnvDefine = /import\.meta\.env['"`]/;
const expoBuiltInName = /^(?:EXPO_.*|NODE_ENV)$/;
const expoAppModule = /^(?:react-native(?:\/|$)|expo(?:-[\w-]+)?(?:\/|$)|@expo\/)/;
// Expo Router API routes, middleware and the static HTML shell run in Node with the full environment.
const expoServerFile = /\+(?:api|middleware|html)\.[cm]?[jt]sx?$|\.server\.[cm]?[jt]sx?$/;
// The Babel config files Expo's loader reads.
const babelConfigNames = [
  'babel.config.js',
  'babel.config.cjs',
  'babel.config.mjs',
  'babel.config.json',
  '.babelrc',
  '.babelrc.js',
  '.babelrc.cjs',
  '.babelrc.mjs',
  '.babelrc.json',
];
const babelEnvPlugin = /environment-variables|dotenv/;

function nearestProject(fileName: string): Project | undefined {
  let project: Project | undefined;
  nearestManifestAnswer(fileName, (manifest, directory) => {
    project = { directory, manifest };
    return true;
  });
  return project;
}

function readConfig(directory: string, names: readonly string[]): string | undefined {
  for (const name of names) {
    try {
      const text = readBoundedFixText(path.join(directory, name), configLimit);
      if (text !== undefined) return text;
    } catch {
      // A missing or unreadable config is the default configuration.
    }
  }
}

function declaresAny(manifest: Manifest, names: readonly string[]): boolean {
  return names.some((name) => declaredRange(manifest, name) !== undefined);
}

function declaresEnvPlugin(manifest: Manifest): boolean {
  return ['dependencies', 'devDependencies'].some((field) => {
    const dependencies = manifest[field];
    return (
      dependencies !== null &&
      typeof dependencies === 'object' &&
      Object.keys(dependencies).some((name) => envInjectingDependency.test(name))
    );
  });
}

function isWriteTarget(node: Node): boolean {
  const parent = node.parent;
  return ts.isBinaryExpression(parent) && parent.left === node && isAssignmentOperator(parent.operatorToken.kind);
}

// `env.NAME`, `env['NAME']` and `const { NAME } = env`, where `isEnv` recognises `env`.
function envReadsIn(node: Node, isEnv: (receiver: Expression) => boolean): EnvRead[] {
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
    const name = staticMemberName(node);
    if (name === undefined || isWriteTarget(node) || !isEnv(unwrapExpression(node.expression))) return [];
    return [{ name, at: node }];
  }
  if (!ts.isVariableDeclaration(node) || !node.initializer || !ts.isObjectBindingPattern(node.name)) return [];
  if (!isEnv(unwrapExpression(node.initializer))) return [];
  return node.name.elements.flatMap((element) => {
    const key = element.propertyName ?? element.name;
    const isNamed = !element.dotDotDotToken && (ts.isIdentifier(key) || ts.isStringLiteralLike(key));
    return isNamed ? [{ name: key.text, at: element }] : [];
  });
}

function collectReads(sourceFile: SourceFile, isEnv: (receiver: Expression) => boolean): EnvRead[] {
  const reads: EnvRead[] = [];
  walkNodes(sourceFile, (node) => {
    reads.push(...envReadsIn(node, isEnv));
  });
  return reads;
}

function isEnvPrefixSetting(node: Node): node is ObjectLiteralElementLike {
  if (!bundled.isPropertyAssignment(node) && !bundled.isShorthandPropertyAssignment(node)) return false;
  const name = node.name;
  return (bundled.isIdentifier(name) || bundled.isStringLiteralLike(name)) && name.text === 'envPrefix';
}

// The `envPrefix` the Vite config sets: undefined when it is computed or set more than once, so no
// prefix is known. The config is parsed with bundled TypeScript, which native scans lack a parser for.
function configuredVitePrefixes(config: string): string[] | undefined {
  const source = bundled.createSourceFile('vite.config.ts', config, bundled.ScriptTarget.Latest, true);
  const settings: ObjectLiteralElementLike[] = [];
  const visit = (node: Node): void => {
    if (isEnvPrefixSetting(node)) settings.push(node);
    bundled.forEachChild(node, visit);
  };
  visit(source);
  if (settings.length === 0) return [defaultVitePrefix];
  const [setting] = settings;
  if (settings.length > 1 || !bundled.isPropertyAssignment(setting)) return;
  const value = bundled.skipOuterExpressions(setting.initializer);
  const items = bundled.isArrayLiteralExpression(value) ? [...value.elements] : [value];
  const literals = items.filter((item) => bundled.isStringLiteralLike(item));
  // Tauri documents `TAURI_ENV_*`; Vite matches the text as a plain prefix.
  return literals.length === items.length ? literals.map(({ text }) => text.replace(/\*$/, '')) : undefined;
}

function checkViteReads(sourceFile: SourceFile, file: string): Finding[] {
  if (!sourceFile.text.includes('import.meta.env')) return [];
  const candidates = collectReads(sourceFile, isImportMetaEnv).filter(({ name }) => !viteBuiltInName.test(name));
  if (candidates.length === 0) return [];
  const project = nearestProject(sourceFile.fileName);
  if (!project || declaredRange(project.manifest, 'vite') === undefined) return [];
  if (declaresAny(project.manifest, viteEnvFrameworks) || declaresEnvPlugin(project.manifest)) return [];
  const config = readConfig(project.directory, viteConfigNames) ?? '';
  if (wholeEnvDefine.test(config)) return [];
  const prefixes = configuredVitePrefixes(config);
  if (!prefixes) return [];
  // A name the config mentions may be published through `define`.
  const configWords = new Set(config.match(/[\w$]+/g));
  const prefixList = prefixes.map((prefix) => `\`${prefix}\``).join(', ');
  return candidates
    .filter(({ name }) => !prefixes.some((prefix) => name.startsWith(prefix)) && !configWords.has(name))
    .map(({ name, at }) =>
      findingAt(
        sourceFile,
        file,
        at,
        'vite-env-missing-prefix',
        `\`import.meta.env.${name}\` is always undefined: Vite puts only variables starting with ${prefixList} and its built-ins (MODE, DEV, PROD, SSR, BASE_URL) on import.meta.env, in client and SSR code alike. Read server-only values through the server runtime instead, and add the prefix only if the value is safe to publish to every visitor.`,
      ),
    );
}

function importsExpoApp(sourceFile: SourceFile): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      !statement.importClause?.isTypeOnly &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      expoAppModule.test(statement.moduleSpecifier.text),
  );
}

function hasUseServerDirective(sourceFile: SourceFile): boolean {
  return sourceFile.statements.some(
    (statement) =>
      ts.isExpressionStatement(statement) &&
      ts.isStringLiteral(statement.expression) &&
      statement.expression.text === 'use server',
  );
}

function checkExpoReads(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (!sourceFile.text.includes('process') || expoServerFile.test(file) || !importsExpoApp(sourceFile)) return [];
  if (hasUseServerDirective(sourceFile)) return [];
  const isEnv = (receiver: Expression) => isProcessEnv(receiver, checker);
  const candidates = collectReads(sourceFile, isEnv).filter(({ name }) => !expoBuiltInName.test(name));
  if (candidates.length === 0) return [];
  const project = nearestProject(sourceFile.fileName);
  if (!project || declaredRange(project.manifest, 'expo') === undefined) return [];
  if (declaredRange(project.manifest, 'next') !== undefined || declaresEnvPlugin(project.manifest)) return [];
  if (babelEnvPlugin.test(readConfig(project.directory, babelConfigNames) ?? '')) return [];
  return candidates.map(({ name, at }) =>
    findingAt(
      sourceFile,
      file,
      at,
      'expo-env-missing-prefix',
      `\`process.env.${name}\` is always undefined in the app: Expo inlines only variables starting with \`EXPO_PUBLIC_\` (and its own EXPO_ built-ins) into the bundle. Keep secrets on a server the app calls, and add the prefix only if the value is safe to publish to every user.`,
    ),
  );
}

function checkClientEnvUnavailable(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (configFile.test(file) || isIgnoredSource(sourceFile, file)) return [];
  return [...checkViteReads(sourceFile, file), ...checkExpoReads(sourceFile, file, checker)];
}

export { checkClientEnvUnavailable };
