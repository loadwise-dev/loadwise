import path from 'node:path';
import * as bundled from 'typescript';
import { parse as parseYaml } from 'yaml';
import { ts, withSyntax } from '../../engine/compiler.js';
import { effectiveProperty, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { Expression, ObjectLiteralExpression, SourceFile } from 'typescript';
import { readTextOutcome } from './component-pages.js';
import { configObject } from './nuxt-sitewide-noindex.js';

// c12 resolves only the first matching config, in its supported extension order.
const CONFIG_EXTENSIONS = ['ts', 'mts', 'cts', 'js', 'mjs', 'cjs', 'json', 'jsonc', 'json5', 'yaml', 'yml', 'toml'];

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function nullProtoRecord(): Record<string, unknown> {
  const record: Record<string, unknown> = Object.create(null);
  return record;
}

function setOwnProperty(target: Record<string, unknown>, key: string, value: unknown): void {
  Object.defineProperty(target, key, {
    value,
    writable: true,
    enumerable: true,
    configurable: true,
  });
}

function ensureNestedRecord(parent: Record<string, unknown>, key: string): Record<string, unknown> {
  const existing = Object.prototype.hasOwnProperty.call(parent, key) ? parent[key] : undefined;
  if (isRecord(existing)) return existing;
  const created = nullProtoRecord();
  setOwnProperty(parent, key, created);
  return created;
}

function unwrapConfigExpression(expression: Expression | undefined): ObjectLiteralExpression | undefined {
  let value = unwrapExpression(expression);
  if (value && ts.isCallExpression(value)) value = unwrapExpression(value.arguments[0]);
  return value && ts.isObjectLiteralExpression(value) ? value : undefined;
}

function commonJsConfigObject(sourceFile: SourceFile): ObjectLiteralExpression | undefined {
  for (const statement of sourceFile.statements) {
    if (ts.isExportAssignment(statement) && statement.isExportEquals) {
      return unwrapConfigExpression(statement.expression);
    }
    if (!ts.isExpressionStatement(statement) || !ts.isBinaryExpression(statement.expression)) continue;
    if (statement.expression.operatorToken.kind !== ts.SyntaxKind.EqualsToken) continue;
    const left = unwrapExpression(statement.expression.left);
    if (!left || !ts.isPropertyAccessExpression(left) || !ts.isIdentifier(left.expression)) continue;
    const isModuleExports = left.expression.text === 'module' && left.name.text === 'exports';
    const isExportsDefault = left.expression.text === 'exports' && left.name.text === 'default';
    if (!isModuleExports && !isExportsDefault) continue;
    const object = unwrapConfigExpression(statement.expression.right);
    if (object) return object;
  }
  return undefined;
}

function parseTomlValue(raw: string): unknown {
  const trimmed = raw.trim();
  if (trimmed === 'true') return true;
  if (trimmed === 'false') return false;
  if (/^-?\d+(?:\.\d+)?$/.test(trimmed)) return Number(trimmed);
  if (
    (trimmed.startsWith('"""') && trimmed.endsWith('"""') && trimmed.length >= 6) ||
    (trimmed.startsWith("'''") && trimmed.endsWith("'''") && trimmed.length >= 6)
  ) {
    return trimmed.slice(3, -3).replace(/^\r?\n/, '');
  }
  if ((trimmed.startsWith('"') && trimmed.endsWith('"')) || (trimmed.startsWith("'") && trimmed.endsWith("'"))) {
    return trimmed.slice(1, -1);
  }
  if (trimmed.startsWith('[') && trimmed.endsWith(']')) {
    const inner = trimmed.slice(1, -1).trim();
    if (!inner) return [];
    return inner.split(',').map((item) => parseTomlValue(item));
  }
  return undefined;
}

function closingQuoteEnd(line: string, index: number, multilineQuote: '"""' | "'''"): number | undefined {
  if (!line.startsWith(multilineQuote, index)) return undefined;
  let end = index + 2;
  const quoteChar = multilineQuote[0];
  while (line[end + 1] === quoteChar) end++;
  return end;
}

function scanTomlLine(
  line: string,
  multilineQuote: '"""' | "'''" | undefined,
): { code: string; multilineQuote: '"""' | "'''" | undefined } {
  let singleQuote: '"' | "'" | undefined;
  for (let index = 0; index < line.length; index++) {
    const char = line[index];
    if (multilineQuote) {
      if (multilineQuote === '"""' && char === '\\') {
        index++;
        continue;
      }
      const end = closingQuoteEnd(line, index, multilineQuote);
      if (end !== undefined) {
        index = end;
        multilineQuote = undefined;
      }
      continue;
    }
    if (singleQuote) {
      if (char === '\\' && singleQuote === '"') index++;
      else if (char === singleQuote) singleQuote = undefined;
      continue;
    }
    if (line.startsWith('"""', index)) {
      multilineQuote = '"""';
      index += 2;
      continue;
    }
    if (line.startsWith("'''", index)) {
      multilineQuote = "'''";
      index += 2;
      continue;
    }
    if (char === '"' || char === "'") {
      singleQuote = char;
      continue;
    }
    if (char === '#') return { code: line.slice(0, index), multilineQuote: undefined };
  }
  return { code: line, multilineQuote };
}

function splitTomlPath(pathText: string): string[] {
  const parts: string[] = [];
  let current = '';
  let quote: string | undefined;
  for (let index = 0; index < pathText.length; index++) {
    const char = pathText[index];
    if (quote) {
      if (char === quote) quote = undefined;
      else current += char;
      continue;
    }
    if (char === '"' || char === "'") {
      quote = char;
      continue;
    }
    if (char === '.') {
      if (current.trim()) parts.push(current.trim());
      current = '';
      continue;
    }
    current += char;
  }
  if (current.trim()) parts.push(current.trim());
  return parts;
}

function parseSimpleToml(text: string): Record<string, unknown> | undefined {
  const root = nullProtoRecord();
  let currentTarget = root;
  let multilineQuote: '"""' | "'''" | undefined;
  let pendingLine = '';
  for (const rawLine of text.split(/\r?\n/)) {
    const scanned = scanTomlLine(rawLine, multilineQuote);
    if (multilineQuote) {
      pendingLine += `\n${scanned.code}`;
      multilineQuote = scanned.multilineQuote;
      if (multilineQuote) continue;
    } else {
      multilineQuote = scanned.multilineQuote;
      if (multilineQuote) {
        pendingLine = scanned.code;
        continue;
      }
      pendingLine = scanned.code;
    }
    const line = pendingLine.trim();
    pendingLine = '';
    if (!line) continue;
    if (line.startsWith('[') && line.endsWith(']')) {
      const sectionParts = splitTomlPath(line.slice(1, -1));
      let cursor = root;
      for (const part of sectionParts) cursor = ensureNestedRecord(cursor, part);
      currentTarget = cursor;
      continue;
    }
    const eqIndex = line.indexOf('=');
    if (eqIndex <= 0) continue;
    const keyParts = splitTomlPath(line.slice(0, eqIndex));
    const value = parseTomlValue(line.slice(eqIndex + 1));
    if (!keyParts.length || value === undefined) continue;
    let cursor = currentTarget;
    for (let index = 0; index < keyParts.length - 1; index++) {
      cursor = ensureNestedRecord(cursor, keyParts[index]);
    }
    setOwnProperty(cursor, keyParts[keyParts.length - 1], value);
  }
  return root;
}

function objectToSourceConfig(
  configFile: string,
  parsed: unknown,
): { config: ObjectLiteralExpression; sourceFile: SourceFile } | undefined {
  if (!isRecord(parsed)) return undefined;
  const sourceFile = bundled.createSourceFile(
    `${configFile}.ts`,
    `export default (${JSON.stringify(parsed)})`,
    bundled.ScriptTarget.Latest,
    true,
  );
  const config = configObject(sourceFile);
  return config ? { config, sourceFile } : undefined;
}

function parseConfigObject(
  configFile: string,
  text: string,
): { config: ObjectLiteralExpression; sourceFile: SourceFile } | undefined {
  const extension = path.extname(configFile).toLowerCase();
  if (extension === '.json' || extension === '.jsonc') {
    const result = bundled.parseConfigFileTextToJson(configFile, text);
    return result.error ? undefined : objectToSourceConfig(configFile, result.config);
  }
  if (extension === '.json5') {
    const sourceFile = bundled.createSourceFile(
      `${configFile}.ts`,
      `export default (${text})`,
      bundled.ScriptTarget.Latest,
      true,
    );
    const config = configObject(sourceFile);
    return config ? { config, sourceFile } : undefined;
  }
  if (extension === '.yaml' || extension === '.yml') {
    try {
      return objectToSourceConfig(configFile, parseYaml(text));
    } catch {
      return undefined;
    }
  }
  if (extension === '.toml') {
    return objectToSourceConfig(configFile, parseSimpleToml(text));
  }
  const sourceFile = bundled.createSourceFile(configFile, text, bundled.ScriptTarget.Latest, true);
  const config = configObject(sourceFile) ?? commonJsConfigObject(sourceFile);
  return config ? { config, sourceFile } : undefined;
}

function nuxtConfigValue<Result>(
  configFile: string | undefined,
  read: (config: ObjectLiteralExpression, sourceFile: SourceFile) => Result,
): Result | undefined {
  if (!configFile) return undefined;
  const outcome = readTextOutcome(configFile);
  if (outcome.status !== 'ok') return undefined;
  return withSyntax(bundled, () => {
    const parsed = parseConfigObject(configFile, outcome.text);
    return parsed && read(parsed.config, parsed.sourceFile);
  });
}

function effectiveConfigProperty(config: ObjectLiteralExpression, name: string) {
  return effectiveProperty(config, name, { guardSpreadGetters: true });
}

export { CONFIG_EXTENSIONS, effectiveConfigProperty, nuxtConfigValue };
