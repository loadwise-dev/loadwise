import fs from 'node:fs';
import path from 'node:path';
import type { ObjectLiteralExpression, SourceFile } from 'typescript';
import { staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../../../shared/types.js';
import { ts } from '../../engine/compiler.js';
import { effectiveConfigProperty, nuxtConfigValue } from './nuxt-config.js';
import { isNuxtGlobal } from './nuxt-globals.js';

const STATIC_ROUTE_SEGMENT = /^[\p{L}\p{N}_.-]+$/u;
const ROUTE_GROUP_SEGMENT = /^\([\p{L}\p{N}_-]+\)$/u;

function isStaticRouteSegment(segment: string): boolean {
  return segment !== '.' && segment !== '..' && STATIC_ROUTE_SEGMENT.test(segment);
}

function routeRuleMatches(pattern: string, routePath: string): boolean {
  if (pattern === '/**' || pattern === '/*' || pattern === routePath) return true;
  if (pattern.endsWith('/**')) {
    const prefix = pattern.slice(0, -3);
    return routePath === prefix || routePath.startsWith(`${prefix}/`);
  }
  return false;
}

function configDisablesSsr(configFile: string | undefined): boolean {
  return (
    nuxtConfigValue(configFile, (config) => {
      const option = effectiveConfigProperty(config, 'ssr');
      return (
        option !== undefined &&
        option !== 'unknown' &&
        ts.isPropertyAssignment(option) &&
        unwrapExpression(option.initializer).kind === ts.SyntaxKind.FalseKeyword
      );
    }) === true
  );
}

function couldContainChildPages(directory: string, visited = new Set<string>()): boolean {
  try {
    const realDirectory = fs.realpathSync(directory);
    if (visited.has(realDirectory)) return false;
    visited.add(realDirectory);
    for (const entry of fs.readdirSync(realDirectory, { withFileTypes: true })) {
      if (entry.name.startsWith('.') || entry.name.startsWith('-')) continue;
      const fullPath = path.join(realDirectory, entry.name);
      if (entry.isDirectory()) {
        if (couldContainChildPages(fullPath, visited)) return true;
      } else if (entry.isSymbolicLink()) {
        try {
          const stat = fs.statSync(fullPath);
          if (stat.isDirectory() && couldContainChildPages(fullPath, visited)) return true;
          if (stat.isFile() && /\.vue$/i.test(entry.name)) return true;
        } catch {
          // Broken symlink cannot serve a child page.
        }
      } else if (entry.isFile() && /\.vue$/i.test(entry.name)) {
        return true;
      }
    }
    return false;
  } catch (error) {
    return !(error instanceof Error && 'code' in error && (error.code === 'ENOENT' || error.code === 'ENOTDIR'));
  }
}

function leafPageRoute(
  pagesDirectory: string,
  segments: readonly string[],
  sourceFile: SourceFile,
  checker: CheckerAdapter,
): string | undefined {
  // A route parent can render on child pages. The index file itself fills the default child route.
  const leaf = segments.at(-1);
  if (leaf !== 'index' && couldContainChildPages(path.join(pagesDirectory, ...segments))) return;
  if (!leaf || /\.(?:client|server)$/.test(leaf) || !isStaticRouteSegment(leaf)) return;
  const folders = segments.slice(0, -1).filter((segment) => !ROUTE_GROUP_SEGMENT.test(segment));
  if (folders.some((segment) => !isStaticRouteSegment(segment))) return;
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) continue;
    const call = statement.expression;
    if (!isNuxtGlobal(call.expression, checker, 'definePageMeta')) continue;
    const options = unwrapExpression(call.arguments[0]);
    if (!options || !ts.isObjectLiteralExpression(options)) return;
    if (['alias', 'path'].some((key) => effectiveConfigProperty(options, key) !== undefined)) return;
  }
  return '/' + (leaf === 'index' ? folders : [...folders, leaf]).join('/');
}

function inlineRouteDisablesSsr(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  let disabled = false;
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) continue;
    const call = statement.expression;
    if (!isNuxtGlobal(call.expression, checker, 'defineRouteRules')) continue;
    const options = unwrapExpression(call.arguments[0]);
    if (!options || !ts.isObjectLiteralExpression(options)) return false;
    const ssr = effectiveConfigProperty(options, 'ssr');
    if (ssr === undefined) continue;
    if (ssr === 'unknown' || !ts.isPropertyAssignment(ssr)) return false;
    disabled = unwrapExpression(ssr.initializer).kind === ts.SyntaxKind.FalseKeyword;
  }
  return disabled;
}

function configMayOverrideRouteRendering(config: ObjectLiteralExpression): boolean {
  const overrides = ['extends', 'extensions', 'hooks', 'nitro', 'router'];
  if (overrides.some((key) => effectiveConfigProperty(config, key) !== undefined)) return true;
  if (
    config.properties.some((property) => {
      if (ts.isSpreadAssignment(property)) return true;
      const name = staticPropertyName(property.name);
      return name === undefined || name.startsWith('$');
    })
  )
    return true;
  const modules = effectiveConfigProperty(config, 'modules');
  if (!modules) return false;
  const list =
    modules !== 'unknown' && ts.isPropertyAssignment(modules) ? unwrapExpression(modules.initializer) : undefined;
  return list === undefined || !ts.isArrayLiteralExpression(list) || list.elements.length > 0;
}

function routeRulesDisableRoute(config: ObjectLiteralExpression, route: string): boolean | undefined {
  const rulesProperty = effectiveConfigProperty(config, 'routeRules');
  if (rulesProperty === undefined) return undefined;
  if (rulesProperty === 'unknown' || !ts.isPropertyAssignment(rulesProperty)) return false;
  const rules = unwrapExpression(rulesProperty.initializer);
  if (!rules || !ts.isObjectLiteralExpression(rules)) return false;
  let disabled = false;
  for (const property of rules.properties) {
    if (ts.isSpreadAssignment(property)) return false;
    const key = staticPropertyName(property.name);
    if (key === undefined) return false;
    if (!routeRuleMatches(key, route)) continue;
    if (!ts.isPropertyAssignment(property)) return false;
    const rule = unwrapExpression(property.initializer);
    if (!rule || !ts.isObjectLiteralExpression(rule)) return false;
    const ssr = effectiveConfigProperty(rule, 'ssr');
    if (ssr === undefined) continue;
    if (ssr === 'unknown' || !ts.isPropertyAssignment(ssr)) return false;
    if (unwrapExpression(ssr.initializer).kind !== ts.SyntaxKind.FalseKeyword) return false;
    disabled = true;
  }
  return disabled ? true : undefined;
}

function routeDisablesServerRendering(
  configFile: string | undefined,
  route: string,
  sourceFile: SourceFile,
  checker: CheckerAdapter,
): boolean {
  const inlineDisabled = inlineRouteDisablesSsr(sourceFile, checker);
  if (!configFile) return inlineDisabled;
  return (
    nuxtConfigValue(configFile, (config) => {
      if (configMayOverrideRouteRendering(config)) return false;
      const fromRules = routeRulesDisableRoute(config, route);
      if (fromRules !== undefined) return fromRules;
      return inlineDisabled;
    }) === true
  );
}

export { configDisablesSsr, leafPageRoute, routeDisablesServerRendering };
