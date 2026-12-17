import fs from 'node:fs';
import path from 'node:path';
import { allDefined, createTable, createColumn, createIndex } from './model.js';
import { direntFolder } from './project-indexes.js';
import { schemaInventory } from './context.js';
import type { Finding } from '../../shared/types.js';
import type { PrismaSchema } from '../types/prisma-schema.js';
import type { SchemaIndex, SchemaIndexKey, SchemaTable } from '../types/schema-model.js';
import { declarationLink, foreignKeyFinding } from '../index-rules/index-rules.js';
import { relativeToWorkingDirectory } from '../../shared/system/posix-path.js';
import { parseJsonFile } from '../../shared/system/read-json.js';
import { snakeCase } from '../../shared/system/text-helpers.js';

interface PrismaAttribute {
  block: boolean;
  name: string;
  args?: string;
}

interface PrismaArguments {
  positional: string[];
  named: Record<string, string>;
}

interface LogicalLine {
  text: string;
  line: number;
  raw: string;
  depth: number;
}

interface SchemaBlock {
  kind: string;
  name: string;
  file: string;
  line: number;
  column: number;
  entries: LogicalLine[];
}

interface PrismaField {
  name: string;
  type: string;
  list: boolean;
  attributes: PrismaAttribute[];
  line: number;
  column: number;
}

interface SchemaSource {
  file: string;
  text: string;
}

interface SourceLocation {
  file: string;
  line: number;
}

interface PackageManifest {
  prisma?: { schema?: unknown };
}

interface SchemaFileFinding extends Finding {
  file: string;
  suggestion?: string;
  related: unknown[];
}

const providerDialects: Record<string, string> = {
  postgresql: 'postgres',
  postgres: 'postgres',
  cockroachdb: 'postgres',
  mysql: 'mysql',
  sqlite: 'sqlite',
  sqlserver: 'sqlserver',
  mongodb: 'mongo',
};
const indexMethods: Record<string, string> = {
  btree: 'btree',
  hash: 'hash',
  gin: 'gin',
  gist: 'gist',
  spgist: 'spgist',
  brin: 'brin',
};
const scalarTypes = new Set([
  'String',
  'Boolean',
  'Int',
  'BigInt',
  'Float',
  'Decimal',
  'DateTime',
  'Json',
  'Bytes',
  'Unsupported',
]);
const PRISMA_CONFIG_FILES = ['prisma.config.ts', 'prisma.config.mts', 'prisma.config.js', 'prisma.config.mjs'];
const CONFIGURED_SCHEMA_PATH = /\bschema\s*:\s*['"`]([^'"`]+)['"`]/;

function stripComment(line: string): string {
  let quoted = false;
  for (let index = 0; index < line.length; index++) {
    const character = line[index];
    if (character === '\\' && quoted) index++;
    else if (character === '"') quoted = !quoted;
    else if (!quoted && character === '/' && line[index + 1] === '/') return line.slice(0, index);
  }
  return line;
}

function depthChange(text: string): number {
  let depth = 0;
  let quoted = false;
  for (let index = 0; index < text.length; index++) {
    const character = text[index];
    if (character === '\\' && quoted) index++;
    else if (character === '"') quoted = !quoted;
    else if (!quoted && (character === '(' || character === '[')) depth++;
    else if (!quoted && (character === ')' || character === ']')) depth--;
  }
  return depth;
}

// Splits on commas outside quotes, brackets and parentheses.
function splitTopLevel(text: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let quoted = false;
  let start = 0;
  for (let index = 0; index < text.length; index++) {
    const character = text[index];
    if (character === '\\' && quoted) index++;
    else if (character === '"') quoted = !quoted;
    else if (quoted) continue;
    else if (character === '(' || character === '[' || character === '{') depth++;
    else if (character === ')' || character === ']' || character === '}') depth--;
    else if (character === ',' && depth === 0) {
      parts.push(text.slice(start, index).trim());
      start = index + 1;
    }
  }
  const last = text.slice(start).trim();
  if (last) parts.push(last);
  return parts;
}

function closingParenthesis(text: string, open: number): number {
  let depth = 0;
  let quoted = false;
  for (let index = open; index < text.length; index++) {
    const character = text[index];
    if (character === '\\' && quoted) index++;
    else if (character === '"') quoted = !quoted;
    else if (quoted) continue;
    else if (character === '(') depth++;
    else if (character === ')' && --depth === 0) return index;
  }
  return text.length;
}

// `@id @map("x") @relation(fields: [a])` -> [{ name: 'id' }, { name: 'map', args: '"x"' }, ...]
function readAttributes(text: string): PrismaAttribute[] {
  const attributes: PrismaAttribute[] = [];
  const pattern = /@(@?)([\w.]+)/g;
  let match: RegExpExecArray | null;
  while ((match = pattern.exec(text))) {
    const attribute: PrismaAttribute = { block: match[1] === '@', name: match[2] };
    if (text[pattern.lastIndex] === '(') {
      const close = closingParenthesis(text, pattern.lastIndex);
      attribute.args = text.slice(pattern.lastIndex + 1, close);
      pattern.lastIndex = close + 1;
    }
    attributes.push(attribute);
  }
  return attributes;
}

function readArguments(text = ''): PrismaArguments {
  const positional: string[] = [];
  const named: Record<string, string> = {};
  for (const part of splitTopLevel(text)) {
    const namedMatch = /^(\w+)\s*:([\s\S]*)$/.exec(part);
    if (namedMatch) named[namedMatch[1]] = namedMatch[2].trim();
    else positional.push(part);
  }
  return { positional, named };
}

function unquote(value: string | undefined): string | undefined {
  const match = /^"((?:[^"\\]|\\.)*)"$/.exec(value?.trim() ?? '');
  return match ? match[1].replaceAll(/\\(.)/g, '$1') : undefined;
}

function listItems(value: string | undefined): string[] {
  const trimmed = value?.trim() ?? '';
  if (!trimmed.startsWith('[') || !trimmed.endsWith(']')) return [];
  return splitTopLevel(trimmed.slice(1, -1));
}

// `name(ops: raw("gin_trgm_ops"))`, `createdAt(sort: Desc)` or a bare field name.
function readIndexKey(item: string): SchemaIndexKey | undefined {
  const match = /^(\w+)\s*(?:\(([\s\S]*)\))?$/.exec(item);
  if (!match) return;
  const key: SchemaIndexKey = { column: match[1] };
  const { named } = readArguments(match[2]);
  if (named.sort) key.direction = named.sort.toLowerCase();
  if (named.ops) {
    const raw = /^raw\(\s*("(?:[^"\\]|\\.)*")\s*\)$/.exec(named.ops);
    key.opclass = raw ? unquote(raw[1]) : snakeCase(named.ops);
  }
  return key;
}

function readPredicate(value: string | undefined): string | undefined {
  if (!value) return;
  const raw = /^raw\(\s*("(?:[^"\\]|\\.)*")\s*\)$/.exec(value);
  return raw ? unquote(raw[1]) : value;
}

// Joins attribute arguments that continue on following lines, keeping the first line's number.
function logicalLines(text: string): LogicalLine[] {
  const lines: LogicalLine[] = [];
  let pending: LogicalLine | undefined;
  for (const [index, raw] of text.split(/\r?\n/).entries()) {
    const content = stripComment(raw);
    if (pending) {
      pending.text += ' ' + content.trim();
      pending.depth += depthChange(content);
    } else {
      pending = { text: content, line: index + 1, raw, depth: depthChange(content) };
    }
    if (pending.depth <= 0) {
      lines.push(pending);
      pending = undefined;
    }
  }
  if (pending) lines.push(pending);
  return lines;
}

function readBlocks(source: SchemaSource): SchemaBlock[] {
  const blocks: SchemaBlock[] = [];
  let current: SchemaBlock | undefined;
  for (const entry of logicalLines(source.text)) {
    const trimmed = entry.text.trim();
    if (!current) {
      const opening = /^(model|view|enum|type|datasource|generator)\s+(\w+)\s*\{(?:(.*)\})?$/.exec(trimmed);
      if (!opening) continue;
      const column = entry.raw.indexOf(opening[2]) + 1;
      current = { kind: opening[1], name: opening[2], file: source.file, line: entry.line, column, entries: [] };
      if (opening[3] === undefined) continue;
      const text = opening[3].trim();
      if (text) current.entries.push({ ...entry, text });
    } else if (trimmed !== '}') {
      if (trimmed) current.entries.push({ ...entry, text: trimmed });
      continue;
    }
    blocks.push(current);
    current = undefined;
  }
  return blocks;
}

function readField(entry: LogicalLine): PrismaField | undefined {
  const match = /^(\w+)\s+(\w+)/.exec(entry.text);
  if (!match) return;
  let end = match[0].length;
  if (entry.text[end] === '(') end = closingParenthesis(entry.text, end) + 1;
  const list = entry.text.startsWith('[]', end);
  if (list) end += 2;
  else if (entry.text[end] === '?') end++;
  return {
    name: match[1],
    type: match[2],
    list,
    attributes: readAttributes(entry.text.slice(end)),
    line: entry.line,
    column: entry.raw.indexOf(entry.text) + 1 || entry.raw.indexOf(match[1]) + 1,
  };
}

// Prisma accepts a single-field index without brackets: `@@index(projectId)`.
function keysFromList(value: string | undefined): SchemaIndexKey[] | undefined {
  const trimmed = value?.trim();
  const items = trimmed && !trimmed.startsWith('[') ? [trimmed] : listItems(value);
  const keys = items.map(readIndexKey);
  return keys.length && allDefined(keys) ? keys : undefined;
}

function blockIndex(attribute: PrismaAttribute, location: SourceLocation): SchemaIndex | undefined {
  const { positional, named } = readArguments(attribute.args);
  const keys = keysFromList(named.fields ?? positional[0]);
  if (!keys) return;
  const method = indexMethods[(named.type ?? 'BTree').toLowerCase()];
  if (!method) return;
  return createIndex({
    name: unquote(named.map ?? named.name),
    keys,
    unique: attribute.name !== 'index',
    primary: attribute.name === 'id',
    method,
    predicate: readPredicate(named.where),
    ...location,
  });
}

function mappedName(attribute: PrismaAttribute | undefined): string | undefined {
  const { named, positional } = readArguments(attribute?.args);
  return unquote(named.name ?? positional[0]);
}

function fieldColumnName(field: PrismaField): string {
  return mappedName(field.attributes.find((attribute) => attribute.name === 'map')) ?? field.name;
}

function buildModel(block: SchemaBlock, schema: PrismaSchema): SchemaTable | undefined {
  const fields = block.entries
    .filter((entry) => !entry.text.startsWith('@@'))
    .map(readField)
    .filter((field): field is PrismaField => field !== undefined);
  const blockAttributes = block.entries.filter((entry) => entry.text.startsWith('@@'));
  if (blockAttributes.some((entry) => /^@@ignore\b/.test(entry.text))) return;
  const mapped = blockAttributes.find((entry) => /^@@map\b/.test(entry.text));
  const tableName = (mapped && mappedName(readAttributes(mapped.text)[0])) ?? block.name;
  const qualifier = blockAttributes.find((entry) => /^@@schema\b/.test(entry.text));
  const namespace = qualifier && mappedName(readAttributes(qualifier.text)[0]);
  const table = createTable({
    name: block.name,
    dbName: namespace ? namespace + '.' + tableName : tableName,
    dialect: schema.dialect,
    file: block.file,
    line: block.line,
    column: block.column,
  });
  table.orm = 'prisma';
  const relations: (Record<string, string> & { type: string })[] = [];
  for (const field of fields) {
    const isModel = !scalarTypes.has(field.type) && !schema.enums.has(field.type);
    if (isModel) {
      const relation = field.attributes.find((attribute) => attribute.name === 'relation');
      if (relation) relations.push({ type: field.type, ...readArguments(relation.args).named });
      continue;
    }
    if (field.attributes.some((attribute) => attribute.name === 'ignore')) continue;
    const type = schema.enums.has(field.type) ? 'enum' : field.list ? field.type + '[]' : field.type;
    const column = createColumn({
      name: field.name,
      dbName: fieldColumnName(field),
      type,
      file: block.file,
      line: field.line,
      column: field.column,
    });
    // `@db.Text` and friends decide how wide a String column really is.
    const nativeType = field.attributes.find((attribute) => attribute.name.startsWith('db.'));
    if (nativeType) column.nativeType = nativeType.name.slice('db.'.length);
    table.columns.set(field.name, column);
    for (const attribute of field.attributes) {
      if (attribute.name !== 'id' && attribute.name !== 'unique') continue;
      table.indexes.push(
        createIndex({
          name: unquote(readArguments(attribute.args).named.map),
          keys: [{ column: field.name }],
          unique: true,
          primary: attribute.name === 'id',
          file: block.file,
          line: field.line,
        }),
      );
    }
  }
  collectBlockIndexes(blockAttributes, block, table);
  for (const relation of relations) {
    const fieldNames = listItems(relation.fields);
    const references = listItems(relation.references);
    fieldNames.forEach((fieldName, position) => {
      const column = table.columns.get(fieldName);
      if (column && references[position]) {
        column.foreignKey = { table: relation.type, column: references[position], position };
      }
    });
  }
  return table;
}

function collectBlockIndexes(blockAttributes: LogicalLine[], block: SchemaBlock, table: SchemaTable): void {
  for (const entry of blockAttributes) {
    for (const attribute of readAttributes(entry.text)) {
      if (!['id', 'unique', 'index'].includes(attribute.name)) continue;
      const index = blockIndex(attribute, { file: block.file, line: entry.line });
      if (index) table.indexes.push(index);
    }
  }
}

function parsePrismaSchema(sources: SchemaSource[]): PrismaSchema {
  const blocks = sources.flatMap(readBlocks);
  const schema: PrismaSchema = {
    dialect: undefined,
    provider: undefined,
    models: new Map(),
    views: new Set(),
    enums: new Set(),
  };
  for (const block of blocks) {
    if (block.kind === 'enum') schema.enums.add(block.name);
    if (block.kind === 'view') schema.views.add(block.name);
    if (block.kind === 'generator') {
      const features = block.entries
        .map((entry) => /^previewFeatures\s*=\s*(\[[^\]]*\])/.exec(entry.text))
        .find(Boolean);
      const enabled = new Set(listItems(features?.[1]).map(unquote));
      if (enabled.has('strictUndefinedChecks')) schema.strictUndefinedChecks = true;
      if (enabled.has('nativeDistinct')) schema.nativeDistinct = true;
      continue;
    }
    if (block.kind !== 'datasource') continue;
    const provider = block.entries.map((entry) => /^provider\s*=\s*("[^"]*")/.exec(entry.text)).find(Boolean);
    schema.provider = unquote(provider?.[1]);
    schema.dialect = schema.provider === undefined ? undefined : providerDialects[schema.provider];
  }
  for (const block of blocks) {
    if (block.kind !== 'model') continue;
    const table = buildModel(block, schema);
    if (table) schema.models.set(table.name, table);
  }
  return schema;
}

function readJson(filename: string): PackageManifest | undefined {
  try {
    return parseJsonFile(filename);
  } catch {
    return undefined;
  }
}

function prismaFilesIn(directory: string): string[] {
  const entries = fs.readdirSync(directory, { withFileTypes: true, recursive: true });
  return entries
    .filter((entry) => entry.isFile() && entry.name.endsWith('.prisma'))
    .map((entry) => path.join(direntFolder(entry), entry.name))
    .filter((filename) => !filename.split(path.sep).includes('node_modules'))
    .sort();
}

// The schema path a prisma.config file names, such as `defineConfig({ schema: 'prisma/schema' })`.
// The file is read as text and never executed.
function configuredSchemaPath(root: string): string | undefined {
  for (const configFile of PRISMA_CONFIG_FILES) {
    let text: string;
    try {
      text = fs.readFileSync(path.join(root, configFile), 'utf8');
    } catch {
      continue;
    }
    const configured = text.match(CONFIGURED_SCHEMA_PATH)?.[1];
    if (configured) return path.resolve(root, configured);
  }
}

// Prisma's own lookup order: package.json#prisma.schema, prisma.config, then prisma/schema.prisma,
// a prisma/schema folder, schema.prisma.
function findPrismaSchemaFiles(root: string): string[] {
  const configured = readJson(path.join(root, 'package.json'))?.prisma?.schema;
  const configFileSchema = configuredSchemaPath(root);
  const candidates = [
    ...(typeof configured === 'string' ? [path.resolve(root, configured)] : []),
    ...(configFileSchema ? [configFileSchema] : []),
    path.join(root, 'prisma', 'schema.prisma'),
    path.join(root, 'prisma', 'schema'),
    path.join(root, 'schema.prisma'),
  ];
  for (const candidate of candidates) {
    try {
      const stat = fs.statSync(candidate, { throwIfNoEntry: false });
      if (stat?.isFile()) return [candidate];
      if (stat?.isDirectory()) {
        const files = prismaFilesIn(candidate);
        if (files.length) return files;
      }
    } catch {
      continue;
    }
  }
  return [];
}

function loadPrismaSchema(root: string): PrismaSchema | undefined {
  const cache = schemaInventory()?.schemas;
  if (cache?.has(root)) return cache.get(root);
  const sources = findPrismaSchemaFiles(root).flatMap((file) => {
    try {
      return [{ file, text: fs.readFileSync(file, 'utf8').replace(/^\uFEFF/, '') }];
    } catch {
      return [];
    }
  });
  const schema = sources.length ? parsePrismaSchema(sources) : undefined;
  cache?.set(root, schema);
  return schema;
}

// `index-missing-foreign-key` findings on the schema file itself, which the source scan never
// visits.
function checkSchemaFile(root: string): SchemaFileFinding[] {
  const schema = loadPrismaSchema(root);
  if (!schema) return [];
  const findings: SchemaFileFinding[] = [];
  for (const table of schema.models.values()) {
    for (const column of table.columns.values()) {
      const finding = column.foreignKey && foreignKeyFinding(table, column.name, 'prisma');
      if (!finding) continue;
      const { message, suggestion, contextualReason } = finding;
      const located = { file: relativeToWorkingDirectory(column.file ?? ''), line: column.line, column: column.column };
      findings.push({
        ...located,
        ruleId: 'index-missing-foreign-key',
        message,
        suggestion,
        related: [declarationLink(table)],
      });
      if (contextualReason) findings[findings.length - 1].contextualReason = contextualReason;
    }
  }
  return findings;
}

export { parsePrismaSchema, findPrismaSchemaFiles, loadPrismaSchema, checkSchemaFile };
