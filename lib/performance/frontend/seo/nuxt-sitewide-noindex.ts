// nuxt-sitewide-noindex: `nuxt.config` marks every route noindex with no condition around it, through a robots
// `app.head.meta` tag, a `'/**'` route rule with `robots: false`, or `site.indexable: false`, so a production deploy
// drops out of search.
import path from 'node:path';
import { ts } from '../../engine/compiler.js';
import { staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { PerformanceRuleContext } from '../../../shared/types.js';
import type { Expression, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
import { walkAll } from '../frontend-helpers.js';
import { packageDependsOn, packageRootOf } from './component-pages.js';
import { hasNoindexDirective, isConditional, literalText, propertyValue } from './sitewide-noindex.js';

const RULE_ID = 'nuxt-sitewide-noindex';
const CONFIG_FILE = /^nuxt\.config\.[cm]?[jt]s$/i;
const ROBOTS_META_NAMES = new Set(['robots', 'googlebot']);
const ALL_ROUTES = '/**';
const OVERRIDABLE_KEYS = ['meta', 'robots', 'indexable'];
const ROBOTS_MODULES = ['@nuxtjs/robots', '@nuxtjs/seo'];
const CONTEXTUAL_REASON =
  'Intentional for private, internal or staging-only apps; confirm this config ships to the public production site.';
const MESSAGE =
  'This Nuxt config marks every route noindex with no environment condition, so search engines drop the whole production site. Set it only outside production (for example from an environment variable), or only on the routes that must stay out of search.';

function property(object: Expression | undefined, name: string): Expression | undefined {
  return object && propertyValue(object, name);
}

// `defineNuxtConfig({ ... })` or a plain `export default { ... }`.
function configObject(sourceFile: SourceFile): ObjectLiteralExpression | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isExportAssignment(statement) || statement.isExportEquals) continue;
    let value = unwrapExpression(statement.expression);
    if (ts.isCallExpression(value)) value = unwrapExpression(value.arguments[0]);
    return value && ts.isObjectLiteralExpression(value) ? value : undefined;
  }
}

function robotsMetaTags(config: ObjectLiteralExpression): Node[] {
  const meta = property(property(property(config, 'app'), 'head'), 'meta');
  if (!meta || !ts.isArrayLiteralExpression(meta)) return [];
  return meta.elements.filter((element) => {
    const tag = unwrapExpression(element);
    const name = literalText(property(tag, 'name'))?.toLowerCase();
    const content = literalText(property(tag, 'content'));
    return name !== undefined && ROBOTS_META_NAMES.has(name) && content !== undefined && hasNoindexDirective(content);
  });
}

// `robots: false` or `robots: 'noindex'` on the rule for every route (the `@nuxtjs/robots` module reads it).
function allRoutesRobots(config: ObjectLiteralExpression): Node | undefined {
  const robots = property(property(property(config, 'routeRules'), ALL_ROUTES), 'robots');
  if (!robots) return;
  const text = literalText(robots);
  if (robots.kind === ts.SyntaxKind.FalseKeyword || (text !== undefined && hasNoindexDirective(text))) return robots;
}

function siteNotIndexable(config: ObjectLiteralExpression): Node | undefined {
  const indexable = property(property(config, 'site'), 'indexable');
  return indexable?.kind === ts.SyntaxKind.FalseKeyword ? indexable : undefined;
}

// Property names set anywhere inside an environment override (`$production`, `$development`, `$env`), whose
// resolved value this file alone does not show. A spread or an override built elsewhere may set any of them.
function overriddenNames(config: ObjectLiteralExpression): Set<string> {
  const names = new Set<string>();
  for (const override of config.properties) {
    const name = override.name && staticPropertyName(override.name);
    if (!name?.startsWith('$')) continue;
    const value = ts.isPropertyAssignment(override) ? unwrapExpression(override.initializer) : undefined;
    if (!value || !ts.isObjectLiteralExpression(value)) return new Set(OVERRIDABLE_KEYS);
    walkAll(value, (node) => {
      if (ts.isSpreadAssignment(node)) OVERRIDABLE_KEYS.forEach((key) => names.add(key));
      const nested = ts.isPropertyAssignment(node) && staticPropertyName(node.name);
      if (nested) names.add(nested);
    });
  }
  return names;
}

function checkNuxtSitewideNoindex(sourceFile: SourceFile, { report }: PerformanceRuleContext): void {
  if (!CONFIG_FILE.test(path.basename(sourceFile.fileName))) return;
  const root = packageRootOf(sourceFile.fileName);
  if (!root || path.dirname(path.resolve(sourceFile.fileName)) !== root) return;
  if (!packageDependsOn(sourceFile.fileName, 'nuxt')) return;
  const config = configObject(sourceFile);
  if (!config) return;
  const overridden = overriddenNames(config);
  // `routeRules` robots and `site.indexable` do nothing unless a robots module reads them.
  const robotsModule = ROBOTS_MODULES.some((name) => packageDependsOn(sourceFile.fileName, name));
  // Each finding with the key an environment override must set again to change it.
  const findings: [string, Node | undefined][] = [
    ...robotsMetaTags(config).map((tag): [string, Node] => ['meta', tag]),
    ['robots', robotsModule ? allRoutesRobots(config) : undefined],
    ['indexable', robotsModule ? siteNotIndexable(config) : undefined],
  ];
  for (const [key, node] of findings)
    if (node && !overridden.has(key) && !isConditional(node)) report(node, RULE_ID, MESSAGE, CONTEXTUAL_REASON);
}

export { checkNuxtSitewideNoindex };
