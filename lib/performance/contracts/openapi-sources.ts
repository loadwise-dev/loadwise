import path from 'node:path';
import { ts } from '../../shared/analysis/compiler.js';
import type { Node } from 'typescript';
import { isYamlDocumentName, parseYamlOpenApi } from './openapi-yaml.js';
import type { ContractFinding, ContractSide } from '../types/contract-findings.js';
import type { SourcePosition } from '../types/source-position.js';

type HttpMethod = 'get' | 'put' | 'post' | 'delete' | 'options' | 'head' | 'patch';
type OpenApiSchema = OpenApiNode | boolean;

/**
 * Any part of an OpenAPI 3 or Swagger 2 document that is read: a schema, parameter, response or
 * request body.
 */
interface OpenApiNode {
  $ref?: string;
  type?: string | string[];
  nullable?: boolean;
  items?: OpenApiSchema;
  properties?: Record<string, OpenApiSchema>;
  allOf?: OpenApiSchema[];
  /** A list of property names on a schema, a flag on a parameter or request body. */
  required?: string[] | boolean;
  readOnly?: boolean;
  enum?: unknown[];
  in?: string;
  name?: string;
  schema?: OpenApiSchema;
  content?: Record<string, OpenApiNode>;
  responses?: Record<string, OpenApiNode>;
  requestBody?: OpenApiNode;
  parameters?: OpenApiNode[];
}

type PathItem = OpenApiNode & Partial<Record<HttpMethod, OpenApiNode>>;

interface OpenApiDocument {
  openapi?: string;
  paths?: Record<string, PathItem>;
  webhooks?: Record<string, PathItem>;
}

interface ResolvedNode {
  schema: OpenApiNode | undefined;
  segments: string[];
}

type Locator = (segments: readonly string[]) => SourcePosition;
type OpenApiReport = (ruleId: string, side: ContractSide, segments: readonly string[], message: string) => void;
type UnresolvedReference = [fromFile: string, reference: string, reason?: string, dependencyCoverage?: 'unknown'];

interface OpenApiReferenceOptions {
  entryFile: string;
  readDocument: (side: ContractSide, file: string) => string | null;
  onUnresolved: (side: ContractSide, ...reference: UnresolvedReference) => void;
  /** Invoked after traversing both documents, before locating the findings. */
  reportFindings?: () => boolean;
}

interface OpenApiSource {
  value: unknown;
  locate: Locator;
}

interface OpenApiSources {
  entryFile: string;
  entry: OpenApiSource & { value: OpenApiDocument };
  jsonSchema31: boolean;
  read: (file: string) => OpenApiSource | undefined;
  unresolved: (...reference: UnresolvedReference) => void;
}

function lineStarts(text: string) {
  const starts = [0];
  for (let index = 0; index < text.length; index++) {
    if (text.charCodeAt(index) === 10) starts.push(index + 1);
  }
  return starts;
}

// Binary search over the line starts, so locating every finding does not rescan the document.
function lineIndex(starts: readonly number[], position: number): SourcePosition {
  let low = 0;
  let high = starts.length - 1;
  while (low < high) {
    const middle = Math.ceil((low + high) / 2);
    if (starts[middle] <= position) low = middle;
    else high = middle - 1;
  }
  return { line: low + 1, column: position - starts[low] + 1 };
}

// Maps a path of keys in the document to a line and column, falling back to the deepest key that
// exists.
function createLocator(text: string) {
  const sourceFile = ts.parseJsonText('document.json', text);
  const root = sourceFile.statements[0]?.expression;
  const starts = lineStarts(text);
  return function locate(segments: readonly string[]): SourcePosition {
    let node: Node | undefined = root;
    for (const segment of segments) {
      const child = childNode(node, segment);
      if (!child) break;
      node = child;
    }
    return lineIndex(starts, node ? node.getStart(sourceFile) : 0);
  };
}

function childNode(node: Node | undefined, segment: string): Node | undefined {
  if (node && ts.isObjectLiteralExpression(node)) {
    for (const property of node.properties) {
      if (!ts.isPropertyAssignment(property)) continue;
      const name = property.name;
      if ((ts.isStringLiteral(name) || ts.isIdentifier(name)) && name.text === segment) return property.initializer;
    }
    return undefined;
  }
  if (node && ts.isArrayLiteralExpression(node)) return node.elements[Number(segment)];
  return undefined;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function isOpenApiNode(value: unknown): value is OpenApiNode {
  return isRecord(value) && !Array.isArray(value);
}

function isPathMap(value: unknown, allowExtensions = false) {
  return (
    isRecord(value) &&
    !Array.isArray(value) &&
    Object.entries(value).every(([key, item]) => (allowExtensions && key.startsWith('x-')) || isOpenApiNode(item))
  );
}

function isOpenApiDocument(value: unknown): value is OpenApiDocument {
  return (
    isRecord(value) &&
    !Array.isArray(value) &&
    (value.openapi === undefined || typeof value.openapi === 'string') &&
    (value.paths === undefined || isPathMap(value.paths, true)) &&
    (value.webhooks === undefined || isPathMap(value.webhooks))
  );
}

function createSources(text: string, side: ContractSide, options: OpenApiReferenceOptions | undefined): OpenApiSources {
  const parse = (source: string, file: string): OpenApiSource => {
    if (isYamlDocumentName(file)) return parseYamlOpenApi(source);
    const value: unknown = JSON.parse(source);
    let locate: Locator | undefined;
    return { value, locate: (segments) => (locate ??= createLocator(source))(segments) };
  };
  const entryFile = options?.entryFile ?? '';
  const parsed = parse(text, entryFile);
  if (!isOpenApiDocument(parsed.value))
    throw new Error('expected an OpenAPI document with object-valued paths, webhooks, and Path Items');
  const entry = { ...parsed, value: parsed.value };
  const sources = new Map<string, OpenApiSource | undefined>([[entryFile, entry]]);
  return {
    entryFile,
    entry,
    jsonSchema31: entry.value.openapi?.startsWith('3.1.') ?? false,
    read(file) {
      if (!sources.has(file)) {
        try {
          const source = options?.readDocument(side, file);
          sources.set(file, source == null ? undefined : parse(source, file));
        } catch {
          sources.set(file, undefined);
        }
      }
      return sources.get(file);
    },
    unresolved: (...reference) => options?.onUnresolved(side, ...reference),
  };
}

function createOpenApiReporter(
  sources: Record<ContractSide, OpenApiSources>,
  options: OpenApiReferenceOptions | undefined,
) {
  const candidates: Parameters<OpenApiReport>[] = [];
  const report: OpenApiReport = (...finding) => {
    candidates.push(finding);
  };
  function locateFindings(): ContractFinding[] {
    if (options?.reportFindings?.() === false) return [];
    const findings: ContractFinding[] = [];
    for (const [ruleId, side, [file, ...segments], message] of candidates) {
      const position = sources[side].read(file)?.locate(segments);
      if (position) findings.push({ ruleId, side, ...position, message, ...(options ? { file } : {}) });
    }
    return findings;
  }
  return { report, locateFindings };
}

function localReferencePath(fromFile: string, resource: string): string | undefined {
  // Decode each component without introducing new separators or Windows path syntax.
  const parts = resource.split('/').map((part) => decodeURIComponent(part));
  if (resource.startsWith('/') || parts.some((part) => /[/:\\?\0]/.test(part))) return undefined;
  const file = path.posix.join(path.posix.dirname(fromFile), ...parts);
  if (file !== '..' && !file.startsWith('../')) return file;
}

function resolveReference(document: OpenApiSources, fromFile: string, reference: string) {
  const fragmentStart = reference.indexOf('#');
  const resource = fragmentStart < 0 ? reference : reference.slice(0, fragmentStart);
  const fragment = fragmentStart < 0 ? '' : reference.slice(fragmentStart + 1);
  let file: string | undefined;
  let pointer: string;
  try {
    file = resource ? localReferencePath(fromFile, resource) : fromFile;
    pointer = decodeURIComponent(fragment);
  } catch {
    return undefined;
  }
  if (file === undefined || (pointer && !pointer.startsWith('/'))) return undefined;
  const segments = pointer
    ? pointer
        .slice(1)
        .split('/')
        .map((part) => part.replaceAll('~1', '/').replaceAll('~0', '~'))
    : [];
  let value: unknown = document.read(file)?.value;
  for (const segment of segments) {
    value = isRecord(value) && Object.hasOwn(value, segment) ? value[segment] : undefined;
  }
  return { value, segments: [file, ...segments] };
}

const unrestrictedSchema: OpenApiNode = {};
const forbiddenSchema: OpenApiNode = {};
const unknownSchema: OpenApiNode = {};
const referenceMetadata = new Set([
  '$ref',
  '$schema',
  '$id',
  '$comment',
  '$anchor',
  '$dynamicAnchor',
  '$defs',
  'title',
  'summary',
  'description',
  'default',
  'deprecated',
  'example',
  'examples',
]);

function hasIdBase(document: OpenApiSources, [file, ...segments]: string[]) {
  let value = document.read(file)?.value;
  for (const segment of segments) {
    if (!isRecord(value) || !Object.hasOwn(value, segment)) return false;
    if (Object.hasOwn(value, '$id') && typeof value.$id === 'string') return true;
    value = value[segment];
  }
  return isRecord(value) && Object.hasOwn(value, '$id') && typeof value.$id === 'string';
}

interface SchemaSiblings {
  schema: OpenApiNode;
  segments: string[];
  reference: string;
}

function intersectSchemaReference(
  document: OpenApiSources,
  resolved: ResolvedNode,
  siblings: SchemaSiblings[],
): ResolvedNode {
  if (!siblings.length || resolved.schema === forbiddenSchema) return resolved;
  const [first] = siblings;
  if (siblings.length === 1 && resolved.schema === unrestrictedSchema) {
    return { schema: first.schema, segments: first.segments };
  }
  document.unresolved(first.segments[0], first.reference, 'schema reference sibling constraints are unsupported');
  return { schema: unknownSchema, segments: first.segments };
}

function resolveDocumentNode(
  document: OpenApiSources,
  value: OpenApiSchema | undefined,
  segments: string[],
  allowBoolean: boolean,
  visit?: (node: OpenApiNode, segments: string[]) => void,
): ResolvedNode {
  if (typeof value === 'boolean' && allowBoolean) {
    return { schema: value ? unrestrictedSchema : forbiddenSchema, segments };
  }
  let schema = isOpenApiNode(value) ? value : undefined;
  const seen = new Set<OpenApiNode>();
  const siblings: SchemaSiblings[] = [];
  while (typeof schema?.$ref === 'string') {
    const { $ref: reference, ...siblingSchema } = schema;
    if (allowBoolean && hasIdBase(document, segments)) {
      document.unresolved(segments[0], reference, 'schema base URI declared by $id is unsupported', 'unknown');
      return { schema: unknownSchema, segments };
    }
    const target = resolveReference(document, segments[0], reference);
    const booleanSchema = typeof target?.value === 'boolean' && allowBoolean;
    if (!target || (!booleanSchema && !isOpenApiNode(target.value)) || seen.has(schema)) {
      document.unresolved(segments[0], reference);
      return { schema: undefined, segments };
    }
    if (
      allowBoolean &&
      Object.keys(siblingSchema).some((key) => !key.startsWith('x-') && !referenceMetadata.has(key))
    ) {
      siblings.push({ schema: siblingSchema, segments, reference });
    }
    visit?.(schema, segments);
    seen.add(schema);
    if (booleanSchema) {
      return intersectSchemaReference(
        document,
        { schema: target.value ? unrestrictedSchema : forbiddenSchema, segments: target.segments },
        siblings,
      );
    }
    schema = isOpenApiNode(target.value) ? target.value : undefined;
    segments = target.segments;
  }
  if (schema) visit?.(schema, segments);
  return intersectSchemaReference(document, { schema, segments }, siblings);
}

function resolveSchema(document: OpenApiSources, schema: OpenApiSchema | undefined, segments: string[]): ResolvedNode {
  return resolveDocumentNode(document, schema, segments, document.jsonSchema31);
}

function resolveNode(document: OpenApiSources, node: OpenApiNode | undefined, segments: string[]): ResolvedNode {
  return resolveDocumentNode(document, node, segments, false);
}

type PathMember = HttpMethod | 'parameters';
const httpMethods: readonly HttpMethod[] = ['get', 'put', 'post', 'delete', 'options', 'head', 'patch'];
const pathMembers: readonly PathMember[] = [...httpMethods, 'parameters'];

function resolvePathItem(document: OpenApiSources, pathItem: PathItem | undefined, segments: string[]) {
  const item: PathItem = {};
  const location = new Map<PathMember, string[]>();
  const resolved = resolveDocumentNode(document, pathItem, segments, false, (value, memberSegments) => {
    const source: PathItem = value;
    for (const member of pathMembers) {
      if (!Object.hasOwn(source, member) || location.has(member)) continue;
      location.set(member, memberSegments);
      if (member === 'parameters') item.parameters = source.parameters;
      else item[member] = source[member];
    }
  });
  if (resolved.schema) return { item, segmentsFor: (member: PathMember) => location.get(member) ?? segments };
}

export {
  createOpenApiReporter,
  createSources,
  forbiddenSchema,
  httpMethods,
  resolveNode,
  resolvePathItem,
  resolveSchema,
  unknownSchema,
  unrestrictedSchema,
};
export type { OpenApiNode, OpenApiReferenceOptions, OpenApiReport, OpenApiSchema, OpenApiSources, PathItem };
