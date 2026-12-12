// Breaking changes between two versions of an OpenAPI 3 or Swagger 2 JSON document.
import {
  createOpenApiReporter,
  createSources,
  httpMethods,
  resolveNode,
  resolvePathItem,
  resolveSchema,
} from './openapi-sources.js';
import type {
  OpenApiNode,
  OpenApiReferenceOptions,
  OpenApiReport,
  OpenApiSchema,
  OpenApiSources,
  PathItem,
} from './openapi-sources.js';
import { displayType, flattenSchema, requestTypeBreaks, responseTypeBreaks, schemaType } from './openapi-schema.js';
import type { SchemaSource, SchemaType } from './openapi-schema.js';
import type { ContractFinding } from '../types/contract-findings.js';

interface ContentPart {
  schema: OpenApiSchema | undefined;
  segments: string[];
}

interface ResponsePart {
  status: string;
  schema?: OpenApiSchema;
  segments: string[];
  mediaType?: string;
  mediaTypes?: Map<string, ContentPart>;
}

interface BodyPart {
  schema?: OpenApiSchema;
  segments: string[];
  mediaType?: string;
  mediaTypes?: Map<string, ContentPart>;
  required: boolean;
  requiredSegments: string[];
  /** The body could not be resolved, so nothing is known about it. */
  unknown: boolean;
}

interface ParameterPart {
  label: string;
  required: boolean;
  type: SchemaType;
  enumValues: unknown[] | undefined;
  segments: string[];
  typeSegments: string[];
  enumSegments: string[];
}

interface OperationPart {
  document: OpenApiSources;
  responses: ResponsePart[];
  body: BodyPart | undefined;
  parameters: Map<string, ParameterPart>;
}

interface ComparisonContext {
  report: OpenApiReport;
  label: string;
}

function collectContent(content: Record<string, OpenApiNode> | undefined, baseSegments: string[]) {
  if (!content || typeof content !== 'object') return undefined;
  const mediaTypes = new Map<string, ContentPart>();
  for (const mime of Object.keys(content)) {
    mediaTypes.set(mime, { schema: content[mime]?.schema, segments: [...baseSegments, 'content', mime, 'schema'] });
  }
  const mediaType = Object.keys(content).find((name) => name.includes('json')) ?? Object.keys(content)[0];
  const chosen = mediaType ? mediaTypes.get(mediaType) : undefined;
  return chosen ? { mediaType, ...chosen, mediaTypes } : undefined;
}

function successResponses(document: OpenApiSources, operation: OpenApiNode, operationSegments: string[]) {
  const responses: ResponsePart[] = [];
  for (const [status, rawResponse] of Object.entries(operation.responses ?? {})) {
    if (!status.startsWith('2')) continue;
    const response = resolveNode(document, rawResponse, [...operationSegments, 'responses', status]);
    const content = collectContent(response.schema?.content, response.segments);
    const schema = content?.schema ?? response.schema?.schema;
    const segments = content ? content.segments : [...response.segments, 'schema'];
    if (content || schema !== undefined) {
      responses.push({ status, schema, segments, mediaType: content?.mediaType, mediaTypes: content?.mediaTypes });
    }
  }
  return responses;
}

function requestBodySchema(
  document: OpenApiSources,
  pathItem: PathItem,
  operation: OpenApiNode,
  pathSegments: string[],
  operationSegments: string[],
): BodyPart | undefined {
  if (operation.requestBody) {
    const body = resolveNode(document, operation.requestBody, [...operationSegments, 'requestBody']);
    if (!body.schema) return { unknown: true, segments: [], required: false, requiredSegments: [] };
    const content = collectContent(body.schema.content, body.segments);
    return {
      schema: content?.schema,
      segments: content?.segments ?? [],
      mediaType: content?.mediaType,
      mediaTypes: content?.mediaTypes,
      required: body.schema.required === true,
      requiredSegments: [...body.segments, 'required'],
      unknown: false,
    };
  }
  // Swagger 2 operations can inherit the body parameter from their path item.
  const owners: [{ parameters?: OpenApiNode[] }, string[]][] = [
    [operation, operationSegments],
    [pathItem, pathSegments],
  ];
  for (const [owner, segments] of owners) {
    for (const [index, parameter] of (owner.parameters ?? []).entries()) {
      const body = resolveNode(document, parameter, [...segments, 'parameters', String(index)]);
      if (!body.schema) return { unknown: true, segments: [], required: false, requiredSegments: [] };
      if (body.schema.in === 'body')
        return {
          schema: body.schema.schema,
          segments: [...body.segments, 'schema'],
          required: body.schema.required === true,
          requiredSegments: [...body.segments, 'required'],
          unknown: false,
        };
    }
  }
}

function parameterMap(
  { document, pathItem, operation, pathSegments, operationSegments }: OperationSource,
  pathPositions: ReadonlyMap<string, number>,
) {
  const parameters = new Map<string, ParameterPart>();
  const owners: [{ parameters?: OpenApiNode[] }, string[]][] = [
    [pathItem, pathSegments],
    [operation, operationSegments],
  ];
  for (const [owner, ownerSegments] of owners) {
    (owner.parameters ?? []).forEach((rawParameter, index) => {
      const segments = [...ownerSegments, 'parameters', String(index)];
      const resolved = resolveNode(document, rawParameter, segments);
      const parameter = resolved.schema;
      if (!parameter || parameter.in === 'body') return;
      const schema =
        parameter.schema !== undefined
          ? resolveSchema(document, parameter.schema, [...resolved.segments, 'schema'])
          : resolved;
      const paramKey =
        parameter.in === 'path' && typeof parameter.name === 'string' && pathPositions.has(parameter.name)
          ? `path:${pathPositions.get(parameter.name)}`
          : `${parameter.in}:${parameter.name}`;
      parameters.set(paramKey, {
        label: `${parameter.in} parameter "${parameter.name}"`,
        required: parameter.required === true || parameter.in === 'path',
        type: schemaType(document, schema.schema, schema.segments),
        enumValues: schema.schema?.enum ?? parameter.enum,
        segments: resolved.segments,
        typeSegments: [...schema.segments, 'type'],
        enumSegments: [...(schema.schema?.enum === undefined ? resolved.segments : schema.segments), 'enum'],
      });
    });
  }
  return parameters;
}

function removedValues(oldValues: unknown, newValues: unknown) {
  if (!Array.isArray(oldValues) || !Array.isArray(newValues)) return [];
  return oldValues.filter((value) => !newValues.includes(value));
}

function compareBodyType(
  { report, label }: ComparisonContext,
  bodyLabel: string,
  typeBreaks: (oldType: SchemaType, newType: SchemaType) => boolean,
  oldBody: SchemaSource,
  newBody: SchemaSource,
) {
  const oldType = schemaType(oldBody.document, oldBody.rawSchema, oldBody.segments);
  const newRoot = resolveSchema(newBody.document, newBody.rawSchema, newBody.segments);
  const newType = schemaType(newBody.document, newRoot.schema, newRoot.segments);
  if (typeBreaks(oldType, newType)) {
    report(
      'api-type-changed',
      'new',
      newRoot.segments,
      `${bodyLabel} of ${label} changed type from ${displayType(oldType)} to ${displayType(newType)}.`,
    );
  }
}

function compareResponses(context: ComparisonContext, oldPart: OperationPart, newPart: OperationPart) {
  const { report, label } = context;
  for (const oldResponse of oldPart.responses) {
    if (oldResponse.schema === undefined) continue;
    const newResponse = newPart.responses.find((response) => response.status === oldResponse.status);
    if (!newResponse) continue;
    const matched =
      oldResponse.mediaType && newResponse.mediaTypes?.has(oldResponse.mediaType)
        ? newResponse.mediaTypes.get(oldResponse.mediaType)
        : undefined;
    const newSchema = matched ? matched.schema : newResponse.schema;
    if (newSchema === undefined) continue;
    const oldBody = {
      document: oldPart.document,
      rawSchema: oldResponse.schema,
      segments: oldResponse.segments,
    };
    const newBody = {
      document: newPart.document,
      rawSchema: newSchema,
      segments: matched ? matched.segments : newResponse.segments,
    };
    compareBodyType(context, `Response body (${oldResponse.status})`, responseTypeBreaks, oldBody, newBody);
    const { fields: oldFields } = flattenSchema(oldBody);
    const { fields: newFields, excludedBranches } = flattenSchema(newBody);
    for (const [fieldKey, oldField] of oldFields) {
      if (oldField.branches.some((branch) => excludedBranches.has(branch))) continue;
      const newField = newFields.get(fieldKey);
      if (!newField) {
        report(
          'api-removed-field',
          'old',
          oldField.segments,
          `Response field "${oldField.label}" of ${label} (${oldResponse.status}) was removed. Clients that read it get undefined or fail to parse the response.`,
        );
      } else if (responseTypeBreaks(oldField.type, newField.type)) {
        report(
          'api-type-changed',
          'new',
          newField.segments,
          `Response field "${newField.label}" of ${label} changed type from ${displayType(oldField.type)} to ${displayType(newField.type)}. Clients that parse it as ${displayType(oldField.type)} break.`,
        );
      }
    }
  }
}

function compareRequestBody(context: ComparisonContext, oldPart: OperationPart, newPart: OperationPart) {
  const { report, label } = context;
  if (newPart.body?.required && !oldPart.body?.required && !oldPart.body?.unknown) {
    report(
      'api-required-input',
      'new',
      newPart.body.requiredSegments,
      `The request body of ${label} is now required. Clients that omit it are rejected.`,
    );
  }
  const matchedNew =
    oldPart.body?.mediaType && newPart.body?.mediaTypes?.has(oldPart.body.mediaType)
      ? newPart.body.mediaTypes.get(oldPart.body.mediaType)
      : undefined;
  const newSchema = matchedNew ? matchedNew.schema : newPart.body?.schema;
  const newSegments = matchedNew ? matchedNew.segments : newPart.body?.segments;
  if (oldPart.body?.schema === undefined || newSchema === undefined || newSegments === undefined) return;
  const oldBody = {
    document: oldPart.document,
    rawSchema: oldPart.body.schema,
    segments: oldPart.body.segments,
  };
  const newBody = {
    document: newPart.document,
    rawSchema: newSchema,
    segments: newSegments,
  };
  compareBodyType(context, 'Request body', requestTypeBreaks, oldBody, newBody);
  const { fields: oldFields, excludedBranches, itemObjects } = flattenSchema(oldBody);
  const { fields: newFields } = flattenSchema(newBody);
  for (const [fieldKey, newField] of newFields) {
    if (newField.branches.some((branch) => excludedBranches.has(branch))) continue;
    const oldField = oldFields.get(fieldKey);
    const oldParent = newField.parentKey === undefined ? undefined : oldFields.get(newField.parentKey);
    if (!oldField && newField.parentKey !== undefined && !oldParent && !itemObjects.has(newField.parentKey)) continue;
    // A descendant of an optional read-only object only inherits writability; the object itself decides whether it is sent.
    if (oldField?.readOnly && oldParent?.readOnly) continue;
    if (newField.required && !newField.readOnly && !(oldField?.required && !oldField.readOnly)) {
      report(
        'api-required-input',
        'new',
        newField.segments,
        `Request field "${newField.label}" of ${label} is now required. Clients that do not send it get a 400 response.`,
      );
    } else if (oldField && requestTypeBreaks(oldField.type, newField.type)) {
      report(
        'api-type-changed',
        'new',
        newField.segments,
        `Request field "${newField.label}" of ${label} changed type from ${displayType(oldField.type)} to ${displayType(newField.type)}. Clients that send ${displayType(oldField.type)} are rejected.`,
      );
    }
    const removed = removedValues(oldField?.enumValues, newField.enumValues);
    if (removed.length) {
      report(
        'api-enum-value-removed',
        'new',
        newField.segments,
        `Request field "${newField.label}" of ${label} no longer accepts ${removed.map((value) => JSON.stringify(value)).join(', ')}. Clients that send it are rejected.`,
      );
    }
  }
}

function compareParameters({ report, label }: ComparisonContext, oldPart: OperationPart, newPart: OperationPart) {
  for (const [key, newParameter] of newPart.parameters) {
    const oldParameter = oldPart.parameters.get(key);
    if (newParameter.required && !oldParameter?.required) {
      report(
        'api-required-input',
        'new',
        newParameter.segments,
        `The ${newParameter.label} of ${label} is now required. Clients that omit it get a 400 response.`,
      );
    } else if (oldParameter && requestTypeBreaks(oldParameter.type, newParameter.type)) {
      report(
        'api-type-changed',
        'new',
        newParameter.typeSegments,
        `The ${newParameter.label} of ${label} changed type from ${displayType(oldParameter.type)} to ${displayType(newParameter.type)}. Clients that send ${displayType(oldParameter.type)} are rejected.`,
      );
    }
    const removed = removedValues(oldParameter?.enumValues, newParameter.enumValues);
    if (removed.length) {
      report(
        'api-enum-value-removed',
        'new',
        newParameter.enumSegments,
        `The ${newParameter.label} of ${label} no longer accepts ${removed.map((value) => JSON.stringify(value)).join(', ')}. Clients that send it are rejected.`,
      );
    }
  }
}

function compareOperation(context: ComparisonContext, oldPart: OperationPart, newPart: OperationPart) {
  compareResponses(context, oldPart, newPart);
  compareRequestBody(context, oldPart, newPart);
  compareParameters(context, oldPart, newPart);
}

interface OperationSource {
  document: OpenApiSources;
  pathItem: PathItem;
  operation: OpenApiNode;
  pathSegments: string[];
  operationSegments: string[];
}

// Consume an unterminated parameter once and leave its text intact.
const pathParameter = /\{([^}]+)(?:\}|$)/g;

function normalizePathTemplate(pathName: string): string {
  return pathName.replaceAll(pathParameter, (token) => (token.endsWith('}') ? '{}' : token));
}

function pathParamPositions(pathName: string) {
  const positions = new Map<string, number>();
  for (const match of pathName.matchAll(pathParameter)) {
    if (match[0].endsWith('}')) positions.set(match[1], positions.size);
  }
  return positions;
}

function matchRenamedPath(
  pathName: string,
  oldPaths: Record<string, OpenApiNode>,
  newPaths: Record<string, OpenApiNode>,
): string {
  if (Object.hasOwn(newPaths, pathName)) return pathName;
  const target = normalizePathTemplate(pathName);
  const oldUnmatched = Object.keys(oldPaths).filter(
    (candidate) => !Object.hasOwn(newPaths, candidate) && normalizePathTemplate(candidate) === target,
  );
  const newUnmatched = Object.keys(newPaths).filter(
    (candidate) => !Object.hasOwn(oldPaths, candidate) && normalizePathTemplate(candidate) === target,
  );
  return oldUnmatched.length === 1 && newUnmatched.length === 1 ? newUnmatched[0] : pathName;
}

function operationParts(source: OperationSource, pathName: string): OperationPart {
  const { document, pathItem, operation, pathSegments, operationSegments } = source;
  return {
    document,
    responses: successResponses(document, operation, operationSegments),
    body: requestBodySchema(document, pathItem, operation, pathSegments, operationSegments),
    parameters: parameterMap(source, pathParamPositions(pathName)),
  };
}

function comparePaths(oldDocument: OpenApiSources, newDocument: OpenApiSources, report: OpenApiReport) {
  const oldPaths = oldDocument.entry.value.paths ?? {};
  const newPaths = newDocument.entry.value.paths ?? {};
  for (const [pathName, rawOldItem] of Object.entries(oldPaths)) {
    const pathSegments = [oldDocument.entryFile, 'paths', pathName];
    const oldPath = resolvePathItem(oldDocument, rawOldItem, pathSegments);
    if (!oldPath) continue;
    const matchedPathName = matchRenamedPath(pathName, oldPaths, newPaths);
    const newPathSegments = [newDocument.entryFile, 'paths', matchedPathName];
    const rawNewItem = newPaths[matchedPathName];
    const newPath = resolvePathItem(newDocument, rawNewItem, newPathSegments);
    if (rawNewItem && !newPath) continue;
    for (const method of httpMethods) {
      const oldOperation = oldPath.item[method];
      if (!oldOperation) continue;
      const label = `${method.toUpperCase()} ${pathName}`;
      const operationSegments = [...oldPath.segmentsFor(method), method];
      const newOperation = newPath?.item[method];
      if (!newPath || !newOperation) {
        report(
          'api-removed-operation',
          'old',
          operationSegments,
          `Operation ${label} was removed. Clients that call it get 404 or 405.`,
        );
        continue;
      }
      compareOperation(
        { report, label },
        operationParts(
          {
            document: oldDocument,
            pathItem: oldPath.item,
            operation: oldOperation,
            pathSegments: oldPath.segmentsFor('parameters'),
            operationSegments,
          },
          pathName,
        ),
        operationParts(
          {
            document: newDocument,
            pathItem: newPath.item,
            operation: newOperation,
            pathSegments: newPath.segmentsFor('parameters'),
            operationSegments: [...newPath.segmentsFor(method), method],
          },
          matchedPathName,
        ),
      );
    }
  }
}

function compareWebhooks(oldDocument: OpenApiSources, newDocument: OpenApiSources, report: OpenApiReport) {
  if (!oldDocument.jsonSchema31) return;
  const newWebhooks = newDocument.jsonSchema31 ? newDocument.entry.value.webhooks : undefined;
  for (const [name, rawOldItem] of Object.entries(oldDocument.entry.value.webhooks ?? {})) {
    const oldPath = resolvePathItem(oldDocument, rawOldItem, [oldDocument.entryFile, 'webhooks', name]);
    if (!oldPath) continue;
    const rawNewItem = newWebhooks?.[name];
    const newPath = resolvePathItem(newDocument, rawNewItem, [newDocument.entryFile, 'webhooks', name]);
    if (rawNewItem && !newPath) continue;
    for (const method of httpMethods) {
      if (!oldPath.item[method] || newPath?.item[method]) continue;
      report(
        'api-removed-operation',
        'old',
        [...oldPath.segmentsFor(method), method],
        `Webhook ${method.toUpperCase()} ${name} was removed. Clients that rely on it stop receiving events.`,
      );
    }
  }
}

function compareOpenApi(oldText: string, newText: string, options?: OpenApiReferenceOptions): ContractFinding[] {
  const oldDocument = createSources(oldText, 'old', options);
  const newDocument = createSources(newText, 'new', options);
  const { report, locateFindings } = createOpenApiReporter({ old: oldDocument, new: newDocument }, options);
  comparePaths(oldDocument, newDocument, report);
  compareWebhooks(oldDocument, newDocument, report);
  return locateFindings();
}

export { compareOpenApi };
