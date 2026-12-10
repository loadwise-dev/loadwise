import { ts } from '../../engine/compiler.js';
import { staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { Expression, ObjectLiteralExpression, SourceFile } from 'typescript';
import { envOverrideExpression, nestedConfigExpression, nuxtConfigValue, propertyExpression } from './nuxt-config.js';

function pageRoutePath(segments: readonly string[]): string {
  const parts = segments.map((segment) => (segment.startsWith('[') ? '*' : segment));
  if (parts.at(-1) === 'index') parts.pop();
  return `/${parts.join('/')}`;
}

function routeRuleMatches(pattern: string, routePath: string): boolean {
  if (pattern === '/**' || pattern === routePath) return true;
  if (pattern === '/*') return routePath === '/' || !routePath.slice(1).includes('/');
  if (pattern.endsWith('/**')) {
    const prefix = pattern.slice(0, -3);
    return routePath === prefix || routePath.startsWith(`${prefix}/`);
  }
  return false;
}

// Nitro resolves route rules through a radix tree and applies the most specific match last, so an exact route beats a
// longer prefix, a longer prefix beats a shorter one, and both beat the single-segment and catch-all patterns.
function routeRuleSpecificity(pattern: string, routePath: string): number | undefined {
  if (!routeRuleMatches(pattern, routePath)) return undefined;
  if (pattern === '/**') return 0;
  if (pattern === '/*') return 1;
  if (pattern === routePath) return 100_000 + routePath.length;
  if (pattern.endsWith('/**')) return 1_000 + pattern.length;
  return 100_000 + pattern.length;
}

function collectMatchingRouteRules(
  rulesExpr: ObjectLiteralExpression,
  routePath: string,
  byPattern: Map<string, { specificity: number; rule: ObjectLiteralExpression | 'unknown' }>,
): boolean {
  for (const property of rulesExpr.properties) {
    if (!ts.isPropertyAssignment(property)) return false;
    const key = staticPropertyName(property.name);
    if (!key) return false;
    const specificity = routeRuleSpecificity(key, routePath);
    if (specificity === undefined) continue;
    const ruleConfig = unwrapExpression(property.initializer);
    const rule = ruleConfig && ts.isObjectLiteralExpression(ruleConfig) ? ruleConfig : 'unknown';
    // Later duplicate keys in an object literal and later env overrides overwrite earlier entries for the same pattern.
    byPattern.set(key, { specificity, rule });
  }
  return true;
}

function routeRuleSsrSetting(
  layers: readonly (Expression | 'unknown' | undefined)[],
  routePath: string,
  sourceFile: SourceFile,
): boolean | 'unknown' | undefined {
  const byPattern = new Map<string, { specificity: number; rule: ObjectLiteralExpression | 'unknown' }>();
  for (const rulesExpr of layers) {
    if (rulesExpr === undefined) continue;
    if (rulesExpr === 'unknown' || !ts.isObjectLiteralExpression(rulesExpr)) return 'unknown';
    if (!collectMatchingRouteRules(rulesExpr, routePath, byPattern)) return 'unknown';
  }
  const matches = [...byPattern.values()].sort((left, right) => right.specificity - left.specificity);
  for (const { rule } of matches) {
    if (rule === 'unknown') return 'unknown';
    const ssr = propertyExpression(rule, 'ssr', sourceFile);
    if (ssr === undefined) continue;
    if (ssr === 'unknown') return 'unknown';
    if (ssr.kind === ts.SyntaxKind.FalseKeyword) return false;
    if (ssr.kind === ts.SyntaxKind.TrueKeyword) return true;
    return 'unknown';
  }
  return undefined;
}

// `true` when server rendering is known to be off, `'unknown'` when the effective setting cannot be established.
function configDisablesSsr({
  configFile,
  segments,
}: {
  configFile?: string;
  segments?: readonly string[];
}): boolean | 'unknown' {
  const disabled = nuxtConfigValue(configFile, (config, sourceFile) => {
    const ssr = envOverrideExpression(config, ['ssr'], sourceFile);
    if (ssr === 'unknown') return 'unknown' as const;
    if (ssr !== undefined) {
      if (ssr.kind === ts.SyntaxKind.FalseKeyword) return true;
      if (ssr.kind !== ts.SyntaxKind.TrueKeyword) return 'unknown' as const;
    }
    const envName = propertyExpression(config, 'envName', sourceFile);
    if (envName === 'unknown') return 'unknown' as const;
    if (!segments) return false;
    const environment = envName && ts.isStringLiteralLike(envName) ? envName.text : 'production';
    const routePath = pageRoutePath(segments);
    const layers = [['routeRules'], [`$${environment}`, 'routeRules'], ['$env', environment, 'routeRules']].map(
      (pathKeys) => nestedConfigExpression(config, pathKeys, sourceFile),
    );
    const setting = routeRuleSsrSetting(layers, routePath, sourceFile);
    if (setting === 'unknown') return 'unknown' as const;
    if (setting !== undefined) return setting === false;
    return false;
  });
  return disabled ?? false;
}

export { configDisablesSsr, routeRuleSsrSetting };
