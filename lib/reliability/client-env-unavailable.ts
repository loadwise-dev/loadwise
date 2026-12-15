// vite-env-missing-prefix and expo-env-missing-prefix: an env variable the build never puts in the
// bundle, so the read is always undefined. Vite fills `import.meta.env` with `VITE_` (or `envPrefix`)
// variables plus its built-ins, in client and SSR code alike; Expo's Babel preset inlines only
// `process.env.EXPO_PUBLIC_*` and its own `EXPO_*` built-ins into the app.
import path from 'node:path';
import { ts } from '../shared/analysis/compiler.js';
import { staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import { errorCode } from '../shared/system/error-code.js';
import { isWorkspaceMember } from '../shared/workspaces.js';
import {
  declaredRange,
  nearestManifestAnswer,
  projectOrWorkspaceDeclares,
} from '../security/exposure/package-manifest.js';
import { isImportMetaEnv, isProcessEnv } from '../security/exposure/client-env.js';
import { readViteEnvConfig } from './vite-env-config.js';
import { createScanCache } from './manifest-snapshot.js';
import { walkNodes } from './walk.js';
import { findingAt, isAssignmentOperator, isIgnoredSource } from './source-helpers.js';
import type { Expression, Node, SourceFile } from 'typescript';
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
// Vite tries these in this order.
const viteConfigNames = [
  'vite.config.js',
  'vite.config.mjs',
  'vite.config.ts',
  'vite.config.cjs',
  'vite.config.mts',
  'vite.config.cts',
];
const viteBuiltInName = /^(?:MODE|DEV|PROD|SSR|BASE_URL)$/;
// Names a tool adds to `import.meta.env` when the project installs it.
const toolEnvNames = [
  { name: /^LEGACY$/, tool: (dependency: string) => dependency === '@vitejs/plugin-legacy' },
  { name: /^VITEST(?:_.*)?$/, tool: (dependency: string) => dependency === 'vitest' },
  {
    name: /^STORYBOOK_/,
    tool: (dependency: string) => dependency === 'storybook' || dependency.startsWith('@storybook/'),
  },
];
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
const envInjectingDependency = /(?:^(?:@[\w.-]+\/)?(?:vite-plugin|unplugin|babel-plugin)-[\w-]*env)|import-meta-env/i;
// A config that defines the whole `import.meta.env` object can publish any name.
// babel-preset-expo 58 inlines these itself; any other `EXPO_` name needs the public prefix.
const expoBuiltInName = /^(?:EXPO_OS|EXPO_SERVER|EXPO_BASE_URL|EXPO_ROUTER_\w+)$/;
const expoPublicPrefix = 'EXPO_PUBLIC_';
const expoAppModule = /^(?:react-native(?:\/|$)|expo(?:-[\w-]+)?(?:\/|$)|@expo\/)/;
// Expo Router API routes, middleware and the static HTML shell run in Node with the full environment.
const expoServerFile = /\+(?:api|middleware|html)\.[cm]?[jt]sx?$|\.server\.[cm]?[jt]sx?$/;
// The Babel config files @babel/core 7 loads (root and file-relative); Expo's loader reads them all.
const babelConfigNames = [
  'babel.config.js',
  'babel.config.cjs',
  'babel.config.mjs',
  'babel.config.json',
  'babel.config.cts',
  'babel.config.ts',
  'babel.config.mts',
  '.babelrc',
  '.babelrc.js',
  '.babelrc.cjs',
  '.babelrc.mjs',
  '.babelrc.json',
  '.babelrc.cts',
];
const babelEnvPlugin = /environment-variables|dotenv/;
// Every source file of a project reads the same configs, so each is read and parsed once per scan.
const viteConfigCache = createScanCache<ReturnType<typeof readViteEnvConfig>>();
const babelConfigCache = createScanCache<boolean>();

function nearestProject(fileName: string): Project | undefined {
  let project: Project | undefined;
  nearestManifestAnswer(fileName, (manifest, directory) => {
    project = { directory, manifest };
    return true;
  });
  return project;
}

// Only a missing file permits falling back to another config or the tool's defaults.
function readConfigFile(directory: string, name: string): string | null | undefined {
  try {
    return readBoundedFixText(path.join(directory, name), configLimit) ?? null;
  } catch (error) {
    return errorCode(error) === 'ENOENT' ? undefined : null;
  }
}

function workspaceOf(project: Project): Project | undefined {
  let workspace: Project | undefined;
  nearestManifestAnswer(project.directory, (manifest, directory) => {
    try {
      if (!isWorkspaceMember(directory, project.directory)) return;
      workspace = { directory, manifest };
      return true;
    } catch {
      return false;
    }
  });
  return workspace;
}

function readConfig(directory: string, names: readonly string[]): string | null | undefined {
  for (const name of names) {
    const text = readConfigFile(directory, name);
    if (text !== undefined) return text;
  }
}

function projectViteConfig(project: Project) {
  const local = readConfig(project.directory, viteConfigNames);
  if (local === null) return;
  const config = readViteEnvConfig(local ?? '');
  if (!config || local !== undefined) return config;
  const workspace = workspaceOf(project);
  if (!workspace) return config;
  const shared = readConfig(workspace.directory, viteConfigNames);
  if (shared === undefined) return config;
  const root = shared === null ? undefined : readViteEnvConfig(shared);
  // A workspace member can run from its own folder or use the root config.
  return root && { ...root, prefixes: [...new Set([...config.prefixes, ...root.prefixes])] };
}

function mayInjectBabelEnv(project: Project): boolean {
  if (babelEnvPlugin.test(JSON.stringify(project.manifest.babel ?? ''))) return true;
  return babelConfigNames.some((name) => {
    const text = readConfigFile(project.directory, name);
    return text === null || (text !== undefined && babelEnvPlugin.test(text));
  });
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

function isSetByInstalledTool(name: string, fileName: string): boolean {
  const entry = toolEnvNames.find((candidate) => candidate.name.test(name));
  return entry !== undefined && projectOrWorkspaceDeclares(fileName, entry.tool);
}

function checkViteReads(sourceFile: SourceFile, file: string): Finding[] {
  if (!sourceFile.text.includes('import.meta.env')) return [];
  const candidates = collectReads(sourceFile, isImportMetaEnv).filter(({ name }) => !viteBuiltInName.test(name));
  if (candidates.length === 0) return [];
  const project = nearestProject(sourceFile.fileName);
  if (!project || !projectOrWorkspaceDeclares(sourceFile.fileName, (name) => name === 'vite')) return [];
  if (declaresAny(project.manifest, viteEnvFrameworks) || declaresEnvPlugin(project.manifest)) return [];
  const viteConfig = viteConfigCache(project.directory, () => projectViteConfig(project));
  if (!viteConfig) return [];
  const { prefixes, definedNames } = viteConfig;
  const prefixList = prefixes.map((prefix) => `\`${prefix}\``).join(', ');
  return candidates
    .filter(({ name }) => !prefixes.some((prefix) => name.startsWith(prefix)) && !definedNames.has(name))
    .filter(({ name }) => !isSetByInstalledTool(name, sourceFile.fileName))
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
  const candidates = collectReads(sourceFile, isEnv).filter(isUninlinedExpoRead);
  if (candidates.length === 0) return [];
  const project = nearestProject(sourceFile.fileName);
  if (!project || !projectOrWorkspaceDeclares(sourceFile.fileName, (name) => name === 'expo')) return [];
  if (declaredRange(project.manifest, 'next') !== undefined || declaresEnvPlugin(project.manifest)) return [];
  if (
    babelConfigCache(project.directory, () => {
      if (mayInjectBabelEnv(project)) return true;
      const workspace = workspaceOf(project);
      return !!workspace && mayInjectBabelEnv(workspace);
    })
  )
    return [];
  return candidates.map(({ name, at }) =>
    findingAt(sourceFile, file, at, 'expo-env-missing-prefix', expoMessage(name)),
  );
}

function hasDefiniteFallback(initializer: Expression | undefined): boolean {
  if (!initializer) return false;
  const value = unwrapExpression(initializer);
  const signedNumber =
    ts.isPrefixUnaryExpression(value) &&
    (value.operator === ts.SyntaxKind.PlusToken || value.operator === ts.SyntaxKind.MinusToken) &&
    ts.isNumericLiteral(unwrapExpression(value.operand));
  return (
    signedNumber ||
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    ts.isObjectLiteralExpression(value) ||
    ts.isArrayLiteralExpression(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

// A public name is inlined when read as a member; a destructured one is filled only by the dev server.
// A template key (`process.env[`EXPO_PUBLIC_X`]`) is left alone: whether it is inlined is unverified.
function isUninlinedExpoRead({ name, at }: EnvRead): boolean {
  if (ts.isElementAccessExpression(at) && ts.isNoSubstitutionTemplateLiteral(unwrapExpression(at.argumentExpression)))
    return false;
  const destructured = ts.isBindingElement(at);
  if (destructured && hasDefiniteFallback(at.initializer)) return false;
  // Metro initializes NODE_ENV on process.env itself; Expo's injected settings use member access.
  if (name === 'NODE_ENV') return false;
  if (name.startsWith(expoPublicPrefix) || expoBuiltInName.test(name)) return destructured;
  return true;
}

function expoMessage(name: string): string {
  if (expoBuiltInName.test(name))
    return `Expo inlines its \`${name}\` build setting only when it is read as a member. Read it as \`process.env.${name}\`.`;
  if (name.startsWith(expoPublicPrefix))
    return `\`${name}\` is undefined in production builds: Expo inlines \`EXPO_PUBLIC_\` variables only where the code reads \`process.env.${name}\` directly, and destructuring \`process.env\` finds them only in development. Read it as \`process.env.${name}\`.`;
  return `\`process.env.${name}\` is always undefined in the app: Expo inlines only variables starting with \`EXPO_PUBLIC_\` (and its own EXPO_OS, EXPO_BASE_URL, EXPO_SERVER and EXPO_ROUTER_ built-ins) into the bundle. Keep secrets on a server the app calls, and add the prefix only if the value is safe to publish to every user.`;
}

function checkClientEnvUnavailable(sourceFile: SourceFile, file: string, checker: CheckerAdapter): Finding[] {
  if (configFile.test(file) || isIgnoredSource(sourceFile, file)) return [];
  return [...checkViteReads(sourceFile, file), ...checkExpoReads(sourceFile, file, checker)];
}

export { checkClientEnvUnavailable };
