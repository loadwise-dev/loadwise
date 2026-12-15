// Schema type resolution, flattening, and compatibility checks for OpenAPI 3 and Swagger 2.
import { isRecord } from '../../shared/system/is-record.js';
import { forbiddenSchema, resolveSchema, unknownSchema, unrestrictedSchema } from './openapi-sources.js';
import type { OpenApiNode, OpenApiSchema, OpenApiSources } from './openapi-sources.js';

// A null segment is traversal into array items. Strings always denote literal property names.
type FieldPath = readonly (string | null)[];

interface FlattenState {
  flattened?: FlattenedFields;
  prefix?: FieldPath;
  depth?: number;
  seen?: Set<OpenApiNode>;
  parentReadOnly?: boolean;
  branches?: string[];
}

interface FlattenedFields {
  fields: Map<string, FlatField>;
  excludedBranches: Set<string>;
  itemObjects: Set<string>;
  visitedFields: number;
}

interface SchemaSource {
  document: OpenApiSources;
  rawSchema: OpenApiSchema | undefined;
  segments: string[];
}

/** One field of a flattened object schema, keyed by its structured path. */
interface FlatField {
  label: string;
  parentKey?: string;
  type: SchemaType;
  required: boolean;
  readOnly: boolean;
  enumValues: unknown[] | undefined;
  segments: string[];
  branches: string[];
}

interface SchemaPart {
  schema: OpenApiNode;
  segments: string[];
}

type SchemaType = string | SchemaType[] | { items: SchemaType };

const maxSchemaDepth = 8;
// The depth cap bounds nesting but not breadth: schemas that share sub-schemas through `$ref` expand once
// per path, so a small document can describe millions of fields. Past this many, the body is too large to
// compare and the entry is reported incomplete rather than silently truncated.
const MAX_FLATTENED_FIELDS = 50_000;
const jsonSchemaTypes = new Set(['array', 'boolean', 'integer', 'null', 'number', 'object', 'string']);
const opaqueSchemaKeywords = ['allOf', 'anyOf', 'oneOf', 'not', 'if', 'const', 'enum', '$dynamicRef'];

function jsonValueKind(value: unknown) {
  if (value === null) return 'null';
  if (Array.isArray(value)) return 'array';
  if (typeof value === 'number' && Number.isInteger(value)) return 'integer';
  return typeof value;
}

function explicitSchemaKinds(document: OpenApiSources, schema: OpenApiNode) {
  if (schema.type === undefined) return undefined;
  const kinds = new Set(Array.isArray(schema.type) ? schema.type : [schema.type]);
  if (typeof schema.type === 'string' && schema.nullable && document.entry.value.openapi?.startsWith('3.0.')) {
    kinds.add('null');
  }
  if (!kinds.size || (Array.isArray(schema.type) && [...kinds].some((kind) => !jsonSchemaTypes.has(kind)))) {
    return ['any'];
  }
  if (!Array.isArray(schema.enum)) return [...kinds].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const matching = schema.enum
    .map(jsonValueKind)
    .filter((kind) => kinds.has(kind) || (kind === 'integer' && kinds.has('number')));
  return [...new Set(matching)].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

function schemaType(
  document: OpenApiSources,
  rawSchema: OpenApiSchema | undefined,
  segments: string[],
  seen = new Set<OpenApiNode>(),
): SchemaType {
  const { schema, segments: schemaSegments } = resolveSchema(document, rawSchema, segments);
  if (!schema || schema === unknownSchema || seen.has(schema)) return 'any';
  if (schema === unrestrictedSchema) return 'unrestricted';
  if (schema === forbiddenSchema) return 'never';
  seen.add(schema);
  try {
    const arrayType = () => {
      if (Object.hasOwn(schema, 'prefixItems')) return { items: 'any' };
      if (schema.items === undefined && document.jsonSchema31) return { items: 'unrestricted' };
      return { items: schemaType(document, schema.items, [...schemaSegments, 'items'], seen) };
    };
    const kinds = explicitSchemaKinds(document, schema);
    if (kinds) {
      if (!kinds.length) return 'never';
      const types = kinds.map((kind) => (kind === 'array' ? arrayType() : kind));
      return types.length === 1 ? types[0] : types;
    }
    if (document.jsonSchema31) {
      return opaqueSchemaKeywords.some((keyword) => Object.hasOwn(schema, keyword)) ? 'any' : 'unrestricted';
    }
    return schema.properties ? 'object' : 'any';
  } finally {
    seen.delete(schema);
  }
}

function compositeParts(
  document: OpenApiSources,
  schema: OpenApiNode | undefined,
  segments: string[],
  seen: Set<OpenApiNode>,
) {
  const parts: SchemaPart[] = [];
  const collect = (rawSchema: OpenApiSchema | undefined, rawSegments: string[]): void => {
    const resolved = resolveSchema(document, rawSchema, rawSegments);
    if (!resolved.schema || seen.has(resolved.schema)) return;
    seen.add(resolved.schema);
    parts.push({ schema: resolved.schema, segments: resolved.segments });
    (resolved.schema.allOf ?? []).forEach((member, index) =>
      collect(member, [...resolved.segments, 'allOf', String(index)]),
    );
  };
  collect(schema, segments);
  return parts;
}

function displayFieldPath(path: FieldPath): string {
  let label = '';
  for (const segment of path) {
    if (segment === null) label += '[]';
    else if (!segment || /[.[\]]/.test(segment)) label += `[${JSON.stringify(segment)}]`;
    else label += label ? `.${segment}` : segment;
  }
  return label;
}

function declaredTypes(schema: OpenApiNode): string[] | undefined {
  if (schema === forbiddenSchema || schema === unknownSchema) return [];
  return typeof schema.type === 'string' ? [schema.type] : schema.type;
}

// A metadata-only allOf member does not relax constraints imposed by its siblings.
function combinedType(previous: SchemaType, next: SchemaType): SchemaType {
  if (next === 'any' || next === 'unrestricted') return previous;
  if (acceptsAll(previous, next)) return next;
  if (acceptsAll(next, previous)) return previous;
  return 'any';
}

// JSON object order is immaterial, including for objects nested inside ordered arrays.
function enumValueKey(value: unknown): string {
  return JSON.stringify(value, (_key, entry: unknown) => {
    if (!isRecord(entry)) return entry;
    return Object.fromEntries(
      Object.keys(entry)
        .sort((left, right) => (left < right ? -1 : left > right ? 1 : 0))
        .map((key) => [key, entry[key]]),
    );
  });
}

function combinedEnums(previous: unknown[] | undefined, next: unknown[] | undefined): unknown[] | undefined {
  if (!previous || !next) return previous ?? next;
  const allowed = new Set(next.map(enumValueKey));
  return previous.filter((value) => allowed.has(enumValueKey(value)));
}

// Flattens object and array fields without conflating an item's path with a literal property name.
// oneOf and anyOf are not walked.
function flattenSchema(
  { document, rawSchema, segments }: SchemaSource,
  {
    flattened = { fields: new Map(), excludedBranches: new Set(), itemObjects: new Set(), visitedFields: 0 },
    prefix = [],
    depth = 0,
    seen = new Set<OpenApiNode>(),
    parentReadOnly = false,
    branches = [],
  }: FlattenState = {},
): FlattenedFields {
  if (depth > maxSchemaDepth) return flattened;
  const { schema, segments: schemaSegments } = resolveSchema(document, rawSchema, segments);
  if (!schema || seen.has(schema)) return flattened;
  const typeSet = declaredTypes(schema);
  const prefixKey = JSON.stringify(prefix);
  const arrayBranch = `array:${prefixKey}`;
  const objectBranch = `object:${prefixKey}`;
  if (typeSet && !typeSet.includes('array')) flattened.excludedBranches.add(arrayBranch);
  if (typeSet && !typeSet.includes('object')) flattened.excludedBranches.add(objectBranch);
  if (typeSet?.includes('array')) {
    const arrayAncestors = new Set(seen);
    arrayAncestors.add(schema);
    flattenSchema(
      { document, rawSchema: schema.items, segments: [...schemaSegments, 'items'] },
      {
        flattened,
        prefix: [...prefix, null],
        depth: depth + 1,
        seen: arrayAncestors,
        parentReadOnly,
        branches: [...branches, arrayBranch],
      },
    );
  }
  if (typeSet && !typeSet.includes('object')) return flattened;
  if (prefix.at(-1) === null) flattened.itemObjects.add(prefixKey);
  const objectBranches = [...branches, objectBranch];
  const visited = new Set(seen);
  const parts = compositeParts(document, schema, schemaSegments, visited);
  const required = new Set(parts.flatMap((part) => (Array.isArray(part.schema.required) ? part.schema.required : [])));
  // allOf composes definitions, so any read-only member makes the property response-only whatever the order.
  const readOnlyNames = new Set(
    parts.flatMap((part) =>
      Object.entries(part.schema.properties ?? {})
        .filter(
          ([name, property]) =>
            resolveSchema(document, property, [...part.segments, 'properties', name]).schema?.readOnly === true,
        )
        .map(([name]) => name),
    ),
  );
  for (const part of parts) {
    for (const [name, property] of Object.entries(part.schema.properties ?? {})) {
      const propertySegments = [...part.segments, 'properties', name];
      const resolved = resolveSchema(document, property, propertySegments);
      const fieldPath = [...prefix, name];
      const readOnly = parentReadOnly || readOnlyNames.has(name);
      if (++flattened.visitedFields > MAX_FLATTENED_FIELDS) {
        throw new Error(
          `schema expands to more than ${MAX_FLATTENED_FIELDS} fields through shared references, too large to compare.`,
        );
      }
      const key = JSON.stringify(fieldPath);
      const previous = flattened.fields.get(key);
      const type = schemaType(document, resolved.schema, resolved.segments);
      flattened.fields.set(key, {
        label: displayFieldPath(fieldPath),
        parentKey: prefix.length ? prefixKey : undefined,
        type: previous ? combinedType(previous.type, type) : type,
        required: required.has(name) || previous?.required === true,
        readOnly: readOnly || previous?.readOnly === true,
        enumValues: combinedEnums(previous?.enumValues, resolved.schema?.enum),
        segments: resolved.segments[0] === propertySegments[0] ? propertySegments : resolved.segments,
        branches: objectBranches,
      });
      flattenSchema(
        { document, rawSchema: property, segments: propertySegments },
        {
          flattened,
          prefix: fieldPath,
          depth: depth + 1,
          seen: visited,
          parentReadOnly: readOnly,
          branches: objectBranches,
        },
      );
    }
  }
  return flattened;
}

// Every integer is a number, so `number` accepts all `integer` values (also as array items).
function acceptsAll(widerType: SchemaType, narrowerType: SchemaType): boolean {
  if (widerType === 'unrestricted' || narrowerType === 'never' || widerType === 'any' || narrowerType === 'any') {
    return true;
  }
  if (Array.isArray(narrowerType)) return narrowerType.every((member) => acceptsAll(widerType, member));
  if (Array.isArray(widerType)) return widerType.some((member) => acceptsAll(member, narrowerType));
  if (widerType === narrowerType || (widerType === 'number' && narrowerType === 'integer')) return true;
  return (
    typeof widerType === 'object' && typeof narrowerType === 'object' && acceptsAll(widerType.items, narrowerType.items)
  );
}

function displayType(type: SchemaType): string {
  if (Array.isArray(type)) return type.map(displayType).join(' | ');
  return typeof type === 'string' ? type : `array<${displayType(type.items)}>`;
}

// Widening a request type and narrowing a response type keep old clients working.
function requestTypeBreaks(oldType: SchemaType, newType: SchemaType) {
  return oldType !== 'any' && newType !== 'any' && !acceptsAll(newType, oldType);
}

function responseTypeBreaks(oldType: SchemaType, newType: SchemaType) {
  return requestTypeBreaks(newType, oldType);
}

export { displayType, enumValueKey, flattenSchema, requestTypeBreaks, responseTypeBreaks, schemaType };
export type { SchemaSource, SchemaType };
