import path from 'node:path';
import * as bundled from 'typescript';
import { parse as parseYaml } from 'yaml';
import { ts, withSyntax } from '../../engine/compiler.js';
import { effectiveProperty, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import { hasBitFlag } from '../../../shared/analysis/ast-helpers.js';
import type { Expression, ObjectLiteralExpression, SourceFile } from 'typescript';
import { readTextOutcome } from './component-pages.js';
import { configObject } from './nuxt-sitewide-noindex.js';
import { commonJsConfigObject, finalCjsLiterals, mutatedCjsKeys } from './nuxt-cjs-config.js';

// c12 resolves only the first matching config, in its supported extension order.
const CONFIG_EXTENSIONS = ['js', 'mjs', 'cjs', 'ts', 'mts', 'cts', 'json', 'jsonc', 'json5', 'yaml', 'yml', 'toml'];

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

interface TomlScanState {
  multilineQuote: '"""' | "'''" | undefined;
  singleQuote: '"' | "'" | undefined;
  bracketDepth: number;
  braceDepth: number;
}

function advanceTomlQuote(text: string, index: number, state: TomlScanState): number | undefined {
  const char = text[index];
  if (state.multilineQuote) {
    if (state.multilineQuote === '"""' && char === '\\') return index + 1;
    const end = closingQuoteEnd(text, index, state.multilineQuote);
    if (end !== undefined) {
      state.multilineQuote = undefined;
      return end;
    }
    return index;
  }
  if (state.singleQuote) {
    if (char === '\\' && state.singleQuote === '"') return index + 1;
    if (char === state.singleQuote) state.singleQuote = undefined;
    return index;
  }
  if (text.startsWith('"""', index)) {
    state.multilineQuote = '"""';
    return index + 2;
  }
  if (text.startsWith("'''", index)) {
    state.multilineQuote = "'''";
    return index + 2;
  }
  if (char === '"' || char === "'") {
    state.singleQuote = char;
    return index;
  }
  return undefined;
}

function updateTomlDepth(char: string, state: TomlScanState): void {
  if (char === '[') state.bracketDepth++;
  else if (char === ']' && state.bracketDepth > 0) state.bracketDepth--;
  else if (char === '{') state.braceDepth++;
  else if (char === '}' && state.braceDepth > 0) state.braceDepth--;
}

function splitTomlList(inner: string): string[] {
  const items: string[] = [];
  let start = 0;
  const state: TomlScanState = { multilineQuote: undefined, singleQuote: undefined, bracketDepth: 0, braceDepth: 0 };
  for (let index = 0; index < inner.length; index++) {
    const quotedEnd = advanceTomlQuote(inner, index, state);
    if (quotedEnd !== undefined) {
      index = quotedEnd;
      continue;
    }
    const char = inner[index];
    if (char === ',' && state.bracketDepth === 0 && state.braceDepth === 0) {
      const part = inner.slice(start, index).trim();
      if (part) items.push(part);
      start = index + 1;
    } else {
      updateTomlDepth(char, state);
    }
  }
  const tail = inner.slice(start).trim();
  if (tail) items.push(tail);
  return items;
}

function findTomlEquals(text: string): number {
  let quote: '"' | "'" | undefined;
  for (let index = 0; index < text.length; index++) {
    const char = text[index];
    if (quote) {
      if (char === '\\' && quote === '"') index++;
      else if (char === quote) quote = undefined;
      continue;
    }
    if (char === '"' || char === "'") {
      quote = char;
      continue;
    }
    if (char === '=') return index;
  }
  return -1;
}

function assignTomlPath(target: Record<string, unknown>, keyPath: string, value: unknown): boolean {
  const keyParts = splitTomlPath(keyPath);
  if (!keyParts.length || value === undefined) return false;
  let cursor = target;
  for (let index = 0; index < keyParts.length - 1; index++) {
    cursor = ensureNestedRecord(cursor, keyParts[index]);
  }
  setOwnProperty(cursor, keyParts[keyParts.length - 1], value);
  return true;
}

function decodeTomlBasicString(raw: string, multiline: boolean): string {
  const body = multiline ? raw.replace(/^\r?\n/, '').replaceAll(/\\\r?\n[ \t\r\n]*/g, '') : raw;
  return body.replaceAll(/\\(?:([btnfr"\\])|u([0-9a-fA-F]{4})|U([0-9a-fA-F]{8}))/g, (match, simple, u4, u8) => {
    if (simple) {
      switch (simple) {
        case 'b':
          return '\b';
        case 't':
          return '\t';
        case 'n':
          return '\n';
        case 'f':
          return '\f';
        case 'r':
          return '\r';
        case '"':
          return '"';
        case '\\':
          return '\\';
      }
    }
    const hex = u4 ?? u8;
    if (!hex) return match;
    const codePoint = Number.parseInt(hex, 16);
    return codePoint <= 0x10ffff ? String.fromCodePoint(codePoint) : match;
  });
}

function parseTomlString(trimmed: string): string | undefined {
  if (trimmed.startsWith('"""') && trimmed.endsWith('"""') && trimmed.length >= 6) {
    return decodeTomlBasicString(trimmed.slice(3, -3), true);
  }
  if (trimmed.startsWith("'''") && trimmed.endsWith("'''") && trimmed.length >= 6) {
    return trimmed.slice(3, -3).replace(/^\r?\n/, '');
  }
  if (trimmed.length >= 2 && trimmed.startsWith('"') && trimmed.endsWith('"')) {
    return decodeTomlBasicString(trimmed.slice(1, -1), false);
  }
  if (trimmed.length >= 2 && trimmed.startsWith("'") && trimmed.endsWith("'")) {
    return trimmed.slice(1, -1);
  }
  return undefined;
}

function parseTomlArray(inner: string): unknown[] | undefined {
  if (!inner) return [];
  const items: unknown[] = [];
  for (const item of splitTomlList(inner)) {
    const parsed = parseTomlValue(item);
    items.push(parsed === undefined ? null : parsed);
  }
  return items;
}

function parseTomlInlineTable(inner: string): Record<string, unknown> | undefined {
  const table = nullProtoRecord();
  if (!inner) return table;
  for (const entry of splitTomlList(inner)) {
    const eqIndex = findTomlEquals(entry);
    if (eqIndex <= 0) return undefined;
    const value = parseTomlValue(entry.slice(eqIndex + 1));
    if (!assignTomlPath(table, entry.slice(0, eqIndex), value)) return undefined;
  }
  return table;
}

function parseTomlNumber(trimmed: string): number | null | undefined {
  if (/^[+-]?\d(?:_?\d)*(?:\.\d(?:_?\d)*)?(?:[eE][+-]?\d(?:_?\d)*)?$/.test(trimmed)) {
    return Number(trimmed.replaceAll('_', ''));
  }
  if (/^0x[0-9a-fA-F](?:_?[0-9a-fA-F])*$/.test(trimmed)) {
    return Number.parseInt(trimmed.slice(2).replaceAll('_', ''), 16);
  }
  if (/^0o[0-7](?:_?[0-7])*$/.test(trimmed)) {
    return Number.parseInt(trimmed.slice(2).replaceAll('_', ''), 8);
  }
  if (/^0b[01](?:_?[01])*$/.test(trimmed)) {
    return Number.parseInt(trimmed.slice(2).replaceAll('_', ''), 2);
  }
  if (/^[+-]?(?:inf|nan)$/.test(trimmed)) return null;
  return undefined;
}

function parseTomlValue(raw: string): unknown {
  const trimmed = raw.trim();
  if (trimmed === 'true') return true;
  if (trimmed === 'false') return false;
  const num = parseTomlNumber(trimmed);
  if (num !== undefined) return num;
  const str = parseTomlString(trimmed);
  if (str !== undefined) return str;
  if (trimmed.startsWith('[') && trimmed.endsWith(']')) return parseTomlArray(trimmed.slice(1, -1).trim());
  if (trimmed.startsWith('{') && trimmed.endsWith('}')) return parseTomlInlineTable(trimmed.slice(1, -1).trim());
  return undefined;
}

function closingQuoteEnd(line: string, index: number, multilineQuote: '"""' | "'''"): number | undefined {
  if (!line.startsWith(multilineQuote, index)) return undefined;
  let end = index + 2;
  const quoteChar = multilineQuote[0];
  while (line[end + 1] === quoteChar) end++;
  return end;
}

function scanTomlLine(line: string, state: TomlScanState): string {
  state.singleQuote = undefined;
  for (let index = 0; index < line.length; index++) {
    const quotedEnd = advanceTomlQuote(line, index, state);
    if (quotedEnd !== undefined) {
      index = quotedEnd;
      continue;
    }
    const char = line[index];
    if (char === '#') return line.slice(0, index);
    updateTomlDepth(char, state);
  }
  return line;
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

function navigateTomlSection(
  root: Record<string, unknown>,
  sectionParts: readonly string[],
  isArrayTable: boolean,
): Record<string, unknown> | undefined {
  if (sectionParts.length === 0) return undefined;
  let cursor = root;
  for (let index = 0; index < sectionParts.length - 1; index++) {
    const part = sectionParts[index];
    const existing = Object.prototype.hasOwnProperty.call(cursor, part) ? cursor[part] : undefined;
    if (Array.isArray(existing)) {
      const last = existing.at(-1);
      if (isRecord(last)) {
        cursor = last;
      } else {
        const next = nullProtoRecord();
        existing.push(next);
        cursor = next;
      }
      continue;
    }
    cursor = ensureNestedRecord(cursor, part);
  }
  const lastPart = sectionParts[sectionParts.length - 1];
  if (!isArrayTable) return ensureNestedRecord(cursor, lastPart);
  const existing = Object.prototype.hasOwnProperty.call(cursor, lastPart) ? cursor[lastPart] : undefined;
  const array = Array.isArray(existing) ? existing : [];
  if (!Array.isArray(existing)) setOwnProperty(cursor, lastPart, array);
  const entry = nullProtoRecord();
  array.push(entry);
  return entry;
}

function parseSimpleToml(text: string): Record<string, unknown> | undefined {
  const root = nullProtoRecord();
  let currentTarget = root;
  const scanState: TomlScanState = {
    multilineQuote: undefined,
    singleQuote: undefined,
    bracketDepth: 0,
    braceDepth: 0,
  };
  let pendingLine = '';
  for (const rawLine of text.split(/\r?\n/)) {
    const wasMultiline =
      scanState.multilineQuote !== undefined || scanState.bracketDepth > 0 || scanState.braceDepth > 0;
    const code = scanTomlLine(rawLine, scanState);
    pendingLine = wasMultiline ? `${pendingLine}\n${code}` : code;
    if (scanState.multilineQuote !== undefined || scanState.bracketDepth > 0 || scanState.braceDepth > 0) {
      continue;
    }
    const line = pendingLine.trim();
    pendingLine = '';
    if (!line) continue;
    if (line.startsWith('[[') && line.endsWith(']]')) {
      const sectionParts = splitTomlPath(line.slice(2, -2));
      currentTarget = navigateTomlSection(root, sectionParts, true) ?? currentTarget;
      continue;
    }
    if (line.startsWith('[') && line.endsWith(']')) {
      const sectionParts = splitTomlPath(line.slice(1, -1));
      currentTarget = navigateTomlSection(root, sectionParts, false) ?? currentTarget;
      continue;
    }
    const eqIndex = findTomlEquals(line);
    if (eqIndex <= 0) continue;
    const value = parseTomlValue(line.slice(eqIndex + 1));
    assignTomlPath(currentTarget, line.slice(0, eqIndex), value);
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
  const mutated = mutatedCjsKeys.get(config);
  if (mutated && (mutated.has('*') || mutated.has(name))) return 'unknown' as const;
  return effectiveProperty(config, name, { guardSpreadGetters: true });
}

function constInitializer(name: string, sourceFile: SourceFile): Expression | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    if (!hasBitFlag(statement.declarationList.flags, ts.NodeFlags.Const)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && declaration.name.text === name && declaration.initializer) {
        return unwrapExpression(declaration.initializer);
      }
    }
  }
  return undefined;
}

// The root identifier of a member access such as `dir.pages`, `dir['pages']` or `dir.pages.slug`.
function memberRootIdentifier(expression: Expression | undefined): bundled.Identifier | undefined {
  let cursor = expression;
  while (cursor) {
    if (ts.isPropertyAccessExpression(cursor) || ts.isElementAccessExpression(cursor)) {
      cursor = unwrapExpression(cursor.expression);
      continue;
    }
    return ts.isIdentifier(cursor) ? cursor : undefined;
  }
  return undefined;
}

function bindingDeclaresName(binding: bundled.BindingName, name: string): boolean {
  if (ts.isIdentifier(binding)) return binding.text === name;
  return binding.elements.some((element) => ts.isBindingElement(element) && bindingDeclaresName(element.name, name));
}

function blockDeclaresName(statements: readonly bundled.Statement[], name: string): boolean {
  for (const statement of statements) {
    if (
      ts.isVariableStatement(statement) &&
      statement.declarationList.declarations.some((d) => bindingDeclaresName(d.name, name))
    ) {
      return true;
    }
    if ((ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) && statement.name?.text === name) {
      return true;
    }
  }
  return false;
}

function shadowsTopLevelName(identifier: bundled.Identifier, sourceFile: SourceFile): boolean {
  for (
    let current: bundled.Node | undefined = identifier.parent;
    current && current !== sourceFile;
    current = current.parent
  ) {
    if (
      ts.isFunctionLike(current) &&
      current.parameters.some((parameter) => bindingDeclaresName(parameter.name, identifier.text))
    ) {
      return true;
    }
    if (ts.isBlock(current) && blockDeclaresName(current.statements, identifier.text)) return true;
    if (
      ts.isCatchClause(current) &&
      current.variableDeclaration &&
      bindingDeclaresName(current.variableDeclaration.name, identifier.text)
    ) {
      return true;
    }
  }
  return false;
}

function targetOfObjectAssign(call: Expression): bundled.Identifier | undefined {
  if (!ts.isCallExpression(call)) return undefined;
  const callee = unwrapExpression(call.expression);
  if (!callee || !ts.isPropertyAccessExpression(callee) || callee.name.text !== 'assign') return undefined;
  const owner = unwrapExpression(callee.expression);
  if (!owner || !ts.isIdentifier(owner) || owner.text !== 'Object') return undefined;
  return memberRootIdentifier(unwrapExpression(call.arguments[0]));
}

// A `const` object initializer is only its effective value while nothing writes to it. Any member write, delete,
// or `Object.assign` target makes the final shape unknown, so callers must not resolve the declaration.
function constObjectMutated(name: string, sourceFile: SourceFile): boolean {
  let mutated = false;
  const isTarget = (root: bundled.Identifier | undefined): boolean =>
    Boolean(root && root.text === name && !shadowsTopLevelName(root, sourceFile));
  const visit = (node: bundled.Node): void => {
    if (mutated) return;
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment &&
      isTarget(memberRootIdentifier(unwrapExpression(node.left)))
    ) {
      mutated = true;
      return;
    }
    if (ts.isDeleteExpression(node) && isTarget(memberRootIdentifier(unwrapExpression(node.expression)))) {
      mutated = true;
      return;
    }
    if (ts.isCallExpression(node) && isTarget(targetOfObjectAssign(node))) {
      mutated = true;
      return;
    }
    bundled.forEachChild(node, visit);
  };
  visit(sourceFile);
  return mutated;
}

function constBindingValue(name: string, sourceFile: SourceFile): Expression | 'unknown' | undefined {
  const initializer = constInitializer(name, sourceFile);
  if (!initializer) return undefined;
  const isObject = ts.isObjectLiteralExpression(initializer) || ts.isArrayLiteralExpression(initializer);
  if (isObject && constObjectMutated(name, sourceFile)) return 'unknown';
  return initializer;
}

function propertyExpression(
  config: ObjectLiteralExpression,
  key: string,
  sourceFile: SourceFile,
): Expression | 'unknown' | undefined {
  const assigned = finalCjsLiterals.get(config)?.get(key);
  if (assigned) return assigned;
  const option = effectiveConfigProperty(config, key);
  if (!option) return undefined;
  if (option === 'unknown') return 'unknown';
  if (ts.isPropertyAssignment(option)) {
    const value = unwrapExpression(option.initializer);
    if (value && ts.isIdentifier(value)) return constBindingValue(value.text, sourceFile) ?? value;
    return value;
  }
  if (ts.isShorthandPropertyAssignment(option)) {
    return constBindingValue(option.name.text, sourceFile) ?? 'unknown';
  }
  return 'unknown';
}

function nestedConfigExpression(
  root: ObjectLiteralExpression,
  keys: readonly string[],
  sourceFile: SourceFile,
): Expression | 'unknown' | undefined {
  let current: Expression | 'unknown' | undefined = root;
  for (const key of keys) {
    if (current === undefined) return undefined;
    if (current === 'unknown' || !ts.isObjectLiteralExpression(current)) return 'unknown';
    current = propertyExpression(current, key, sourceFile);
  }
  return current;
}

function envOverrideExpression(
  config: ObjectLiteralExpression,
  keys: readonly string[],
  sourceFile: SourceFile,
): Expression | 'unknown' | undefined {
  const envName = propertyExpression(config, 'envName', sourceFile);
  if (envName === 'unknown') return 'unknown';
  const environment = envName && ts.isStringLiteralLike(envName) ? envName.text : 'production';
  const envLayer = nestedConfigExpression(config, ['$env', environment, ...keys], sourceFile);
  if (envLayer !== undefined) return envLayer;
  const dollarLayer = nestedConfigExpression(config, [`$${environment}`, ...keys], sourceFile);
  if (dollarLayer !== undefined) return dollarLayer;
  return nestedConfigExpression(config, keys, sourceFile);
}

export {
  CONFIG_EXTENSIONS,
  effectiveConfigProperty,
  envOverrideExpression,
  nestedConfigExpression,
  nuxtConfigValue,
  propertyExpression,
};
