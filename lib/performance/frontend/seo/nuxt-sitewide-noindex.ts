// nuxt-sitewide-noindex: `nuxt.config` marks every route noindex with no condition around it, through a robots
// `app.head.meta` tag, a `'/**'` route rule with `robots: false`, or `site.indexable: false`, so a production deploy
// drops out of search.
import path from 'node:path';
import { ts } from '../../engine/compiler.js';
import { effectiveProperty, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { PerformanceRuleContext } from '../../../shared/types.js';
import type { Expression, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
import { packageDependsOn, packageRootOf } from './component-pages.js';
import { hasNoindexDirective, isConditional, literalText } from './sitewide-noindex.js';

const RULE_ID = 'nuxt-sitewide-noindex';
const CONFIG_FILE = /^nuxt\.config\.[cm]?[jt]s$/i;
const ROBOTS_META_NAMES = new Set(['robots', 'googlebot']);
const ALL_ROUTES = '/**';
const META_PATH = ['app', 'head', 'meta'];
const ROBOTS_PATH = ['routeRules', ALL_ROUTES, 'robots'];
const INDEXABLE_PATH = ['site', 'indexable'];
const ROBOTS_MODULES = ['@nuxtjs/robots', '@nuxtjs/seo'];
const CONTEXTUAL_REASON =
  'Intentional for private, internal or staging-only apps; confirm this config ships to the public production site.';
const MESSAGE =
  'This Nuxt config marks every route noindex with no environment condition, so search engines drop the whole production site. Set it only outside production (for example from an environment variable), or only on the routes that must stay out of search.';

function configValue(
  root: Expression | 'unknown' | undefined,
  keys: readonly string[],
): Expression | 'unknown' | undefined {
  let value = root;
  for (const key of keys) {
    if (value === undefined) return;
    if (value === 'unknown' || !ts.isObjectLiteralExpression(value)) return 'unknown';
    const property = effectiveProperty(value, key);
    if (!property) return;
    if (property === 'unknown' || !ts.isPropertyAssignment(property)) return 'unknown';
    value = unwrapExpression(property.initializer);
  }
  return value;
}

// `defineNuxtConfig({ ... })` or a plain `export default { ... }`.
function configObject(sourceFile: SourceFile): ObjectLiteralExpression | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isExportAssignment(statement) || statement.isExportEquals) continue;
    let value = unwrapExpression(statement.expression);
    if (ts.isCallExpression(value)) {
      const callee = unwrapExpression(value.expression);
      if (!ts.isIdentifier(callee) || callee.text !== 'defineNuxtConfig') return undefined;
      value = unwrapExpression(value.arguments[0]);
    }
    return value && ts.isObjectLiteralExpression(value) ? value : undefined;
  }
}

function robotsMetaTags(meta: Expression | 'unknown' | undefined): Node[] {
  if (meta === undefined || meta === 'unknown' || !ts.isArrayLiteralExpression(meta)) return [];
  return meta.elements.filter((element) => {
    const tag = unwrapExpression(element);
    const nameValue = configValue(tag, ['name']);
    const contentValue = configValue(tag, ['content']);
    const name = nameValue !== 'unknown' ? literalText(nameValue)?.toLowerCase() : undefined;
    const content = contentValue !== 'unknown' ? literalText(contentValue) : undefined;
    return name !== undefined && ROBOTS_META_NAMES.has(name) && content !== undefined && hasNoindexDirective(content);
  });
}

// `robots: false` or `robots: 'noindex'` on the rule for every route (the `@nuxtjs/robots` module reads it).
function robotsExclude(robots: Expression): boolean {
  const text = literalText(robots);
  return robots.kind === ts.SyntaxKind.FalseKeyword || (text !== undefined && hasNoindexDirective(text));
}

function allRoutesRobots(config: ObjectLiteralExpression): Node | undefined {
  const robots = configValue(config, ROBOTS_PATH);
  if (robots && robots !== 'unknown' && robotsExclude(robots)) return robots;
}

function siteNotIndexable(config: ObjectLiteralExpression): Node | undefined {
  const indexable = configValue(config, INDEXABLE_PATH);
  if (indexable && indexable !== 'unknown' && indexable.kind === ts.SyntaxKind.FalseKeyword) return indexable;
}

function hasIndexableRobotsMeta(meta: Expression): boolean {
  if (!ts.isArrayLiteralExpression(meta)) return false;
  return meta.elements.some((element) => {
    const tag = unwrapExpression(element);
    const nameValue = configValue(tag, ['name']);
    const contentValue = configValue(tag, ['content']);
    const name = nameValue !== 'unknown' ? literalText(nameValue)?.toLowerCase() : undefined;
    const content = contentValue !== 'unknown' ? literalText(contentValue) : undefined;
    return name !== undefined && ROBOTS_META_NAMES.has(name) && content !== undefined && !hasNoindexDirective(content);
  });
}

function overriddenInProduction(config: ObjectLiteralExpression, keys: readonly string[]): boolean {
  const envName = configValue(config, ['envName']);
  const environment = envName && envName !== 'unknown' ? (literalText(envName) ?? 'production') : 'production';
  // c12 gives $env.<name> priority over the matching $<name> configuration.
  const value =
    configValue(config, ['$env', environment, ...keys]) ?? configValue(config, [`$${environment}`, ...keys]);
  if (value === undefined || value === 'unknown') return false;
  if (keys === ROBOTS_PATH) return !robotsExclude(value);
  if (keys === INDEXABLE_PATH) return value.kind !== ts.SyntaxKind.FalseKeyword;
  return robotsMetaTags(value).length === 0 && hasIndexableRobotsMeta(value);
}

function listContainsRobotsModule(modules: Expression | 'unknown' | undefined): boolean {
  if (!modules || modules === 'unknown' || !ts.isArrayLiteralExpression(modules)) return false;
  return modules.elements.some((element) => {
    const value = unwrapExpression(element);
    if (value && ts.isStringLiteralLike(value) && ROBOTS_MODULES.includes(value.text)) return true;
    if (value && ts.isArrayLiteralExpression(value)) {
      const first = unwrapExpression(value.elements[0]);
      return Boolean(first && ts.isStringLiteralLike(first) && ROBOTS_MODULES.includes(first.text));
    }
    return false;
  });
}

function hasActiveRobotsModule(config: ObjectLiteralExpression): boolean {
  if (listContainsRobotsModule(configValue(config, ['modules']))) return true;
  const envName = configValue(config, ['envName']);
  const environment = envName && envName !== 'unknown' ? (literalText(envName) ?? 'production') : 'production';
  return (
    listContainsRobotsModule(configValue(config, ['$env', environment, 'modules'])) ||
    listContainsRobotsModule(configValue(config, [`$${environment}`, 'modules']))
  );
}

function checkNuxtSitewideNoindex(sourceFile: SourceFile, { report }: PerformanceRuleContext): void {
  if (!CONFIG_FILE.test(path.basename(sourceFile.fileName))) return;
  const root = packageRootOf(sourceFile.fileName);
  if (!root || path.dirname(path.resolve(sourceFile.fileName)) !== root) return;
  if (!packageDependsOn(sourceFile.fileName, 'nuxt')) return;
  const config = configObject(sourceFile);
  if (!config) return;
  // `routeRules` robots and `site.indexable` do nothing unless a robots module is installed and loaded by Nuxt.
  const robotsModule =
    ROBOTS_MODULES.some((name) => packageDependsOn(sourceFile.fileName, name)) && hasActiveRobotsModule(config);
  // Each finding with the key an environment override must set again to change it.
  const findings: [readonly string[], Node | undefined][] = [
    ...robotsMetaTags(configValue(config, META_PATH)).map((tag): [readonly string[], Node] => [META_PATH, tag]),
    [ROBOTS_PATH, robotsModule ? allRoutesRobots(config) : undefined],
    [INDEXABLE_PATH, robotsModule ? siteNotIndexable(config) : undefined],
  ];
  for (const [keys, node] of findings)
    if (node && !overriddenInProduction(config, keys) && !isConditional(node))
      report(node, RULE_ID, MESSAGE, CONTEXTUAL_REASON);
}

export { checkNuxtSitewideNoindex, configObject };
