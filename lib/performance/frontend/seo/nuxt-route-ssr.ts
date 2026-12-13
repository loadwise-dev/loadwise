import fs from 'node:fs';
import path from 'node:path';
import type { ObjectLiteralExpression, SourceFile } from 'typescript';
import { staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../../../shared/types.js';
import { ts } from '../../../shared/analysis/compiler.js';
import {
  effectiveConfigProperty,
  envOverrideExpression,
  nestedConfigExpression,
  nuxtConfigValue,
  propertyExpression,
} from './nuxt-config.js';
import { pageRoutePath, ROUTE_GROUP_SEGMENT, routeRuleSsrSetting } from './nuxt-route-rules.js';
import { isNuxtGlobal } from './nuxt-globals.js';

const STATIC_ROUTE_SEGMENT = /^[\p{L}\p{N}_.-]+$/u;
// `[id]`, `[[id]]` or `[...slug]`: a parameter, which route rules match through their `*` and `**` patterns.
const DYNAMIC_ROUTE_SEGMENT = /^\[\[?(?:\.\.\.)?[\p{L}\p{N}_-]+\]\]?$/u;

function isRouteSegment(segment: string): boolean {
  if (DYNAMIC_ROUTE_SEGMENT.test(segment)) return true;
  return segment !== '.' && segment !== '..' && STATIC_ROUTE_SEGMENT.test(segment);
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
  if (!leaf || /\.(?:client|server)$/.test(leaf) || !isRouteSegment(leaf)) return;
  const folders = segments.slice(0, -1).filter((segment) => !ROUTE_GROUP_SEGMENT.test(segment));
  if (folders.some((segment) => !isRouteSegment(segment))) return;
  for (const statement of sourceFile.statements) {
    if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) continue;
    const call = statement.expression;
    if (!isNuxtGlobal(call.expression, checker, 'definePageMeta')) continue;
    const options = unwrapExpression(call.arguments[0]);
    if (!options || !ts.isObjectLiteralExpression(options)) return;
    if (['alias', 'path'].some((key) => effectiveConfigProperty(options, key) !== undefined)) return;
  }
  return pageRoutePath(segments);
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
      return name === undefined || (name.startsWith('$') && name !== '$production' && name !== '$env');
    })
  )
    return true;
  const modules = effectiveConfigProperty(config, 'modules');
  if (!modules) return false;
  const list =
    modules !== 'unknown' && ts.isPropertyAssignment(modules) ? unwrapExpression(modules.initializer) : undefined;
  return list === undefined || !ts.isArrayLiteralExpression(list) || list.elements.length > 0;
}

function routeDisablesServerRendering(
  configFile: string | undefined,
  route: string,
  sourceFile: SourceFile,
  checker: CheckerAdapter,
): boolean {
  if (!configFile) return false;
  const decision = nuxtConfigValue<boolean | 'inline'>(configFile, (config, configSourceFile) => {
    if (configMayOverrideRouteRendering(config)) return false;
    const envName = propertyExpression(config, 'envName', configSourceFile);
    if (envName === 'unknown') return false;
    const environment = envName && ts.isStringLiteralLike(envName) ? envName.text : 'production';
    const layers = [['routeRules'], [`$${environment}`, 'routeRules'], ['$env', environment, 'routeRules']].map(
      (pathKeys) => nestedConfigExpression(config, pathKeys, configSourceFile),
    );
    const setting = routeRuleSsrSetting(layers, route, configSourceFile);
    if (setting === 'unknown') return false;
    if (setting !== undefined) return setting === false;
    const inlineRules = envOverrideExpression(config, ['experimental', 'inlineRouteRules'], configSourceFile);
    return inlineRules !== 'unknown' && inlineRules?.kind === ts.SyntaxKind.TrueKeyword ? 'inline' : false;
  });
  // The config reader temporarily uses bundled syntax. The page may belong to the native compiler.
  return decision === 'inline' ? inlineRouteDisablesSsr(sourceFile, checker) : decision === true;
}

export { leafPageRoute, routeDisablesServerRendering };
