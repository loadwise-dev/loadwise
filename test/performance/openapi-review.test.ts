import assert from 'node:assert/strict';
import { test } from 'node:test';
import { compareOpenApi } from '../../lib/performance/contracts/openapi.js';

function contract(request: unknown, response: unknown) {
  return JSON.stringify({
    openapi: '3.1.0',
    paths: {
      '/orders': {
        post: {
          requestBody: { content: { 'application/json': { schema: request } } },
          responses: { 200: { content: { 'application/json': { schema: response } } } },
        },
      },
    },
  });
}

test('allOf intersects JSON enums by value, preserving array order and ignoring object key order', () => {
  const object = { nested: { left: 1, right: 2 } };
  const reordered = { nested: { right: 2, left: 1 } };
  const item = [1, object];
  const schema = (...groups: unknown[][]) =>
    contract({ allOf: groups.map((values) => ({ properties: { choice: { enum: values } } })) }, {});
  const original = schema([object, item, 'excluded'], [reordered, [1, reordered]]);
  assert.deepEqual(compareOpenApi(original, schema([reordered, item])), []);
  assert.deepEqual(compareOpenApi(schema([object, item]), original), []);
  const removed = compareOpenApi(original, schema([reordered, [object, 1]]));
  assert.deepEqual(
    removed.map(({ ruleId }) => ruleId),
    ['api-enum-value-removed'],
  );
  assert.ok(removed[0].message.includes(JSON.stringify(item)));
});

test('reports new required fields in existing array items', () => {
  const previous = { type: 'array', items: { type: 'object' } };
  const updated = {
    type: 'array',
    items: { type: 'object', required: ['name'], properties: { name: { type: 'string' } } },
  };
  const named = (items: unknown) => ({ type: 'object', properties: { items } });
  for (const [oldSchema, newSchema, label] of [
    [previous, updated, '[].name'],
    [named(previous), named(updated), 'items[].name'],
  ] as const) {
    const newDocument = contract(newSchema, {});
    const findings = compareOpenApi(contract(oldSchema, {}), newDocument);
    assert.deepEqual(
      findings.map(({ ruleId, line, column }) => [ruleId, line, column]),
      [['api-required-input', 1, newDocument.indexOf('"name":{') + '"name":'.length + 1]],
    );
    assert.ok(findings[0].message.includes(`"${label}"`));
  }
  assert.deepEqual(compareOpenApi(contract({ type: 'object' }, {}), contract(named(updated), {})), []);
});

test('invalid entry shapes do not masquerade as an empty contract', () => {
  const valid = contract({}, {});
  for (const invalid of [
    '[]',
    'true',
    '{"paths":[]}',
    '{"webhooks":false}',
    '{"paths":{"/orders":false}}',
    '{"webhooks":{"created":null}}',
  ]) {
    assert.throws(() => compareOpenApi(valid, invalid), /expected an OpenAPI document/);
  }
  assert.deepEqual(
    compareOpenApi(valid, '{"paths":{}}').map(({ ruleId }) => ruleId),
    ['api-removed-operation'],
  );
});

test('OpenAPI 3.1 accepts Boolean schemas and treats false as accepting no values', () => {
  const previous = contract({ $ref: './input.json' }, true);
  const next = contract({ $ref: './input.json' }, false);
  const unresolved: string[] = [];
  const compare = (before: string, after: string) =>
    compareOpenApi(before, after, {
      entryFile: 'openapi.json',
      readDocument: (side) => (side === 'old' ? 'true' : 'false'),
      onUnresolved: (_side, _file, ref) => unresolved.push(ref),
    });
  assert.deepEqual(
    compare(previous, next).map(({ ruleId }) => ruleId),
    ['api-type-changed'],
  );
  assert.deepEqual(unresolved, []);
  const pathReference = JSON.stringify({ openapi: '3.1.0', paths: { '/orders': { $ref: './input.json' } } });
  const inlinePath = JSON.stringify({ openapi: '3.1.0', paths: { '/orders': { get: {} } } });
  compare(pathReference, inlinePath);
  compare(inlinePath, pathReference);
  assert.deepEqual(unresolved, ['./input.json', './input.json']);
});

test('schema bases from $id never fall back to the physical document location', () => {
  const before = contract({ $ref: './schema.json#/properties/item' }, {});
  const after = before;
  const loaded: string[] = [];
  const unresolved = new Set<string>();
  const findings = compareOpenApi(before, after, {
    entryFile: 'openapi.json',
    readDocument: (side, file) => {
      loaded.push(file);
      if (file === 'schema.json') return '{"$id":"v2/schema.json","properties":{"item":{"$ref":"./item.json"}}}';
      return side === 'old' ? '{"type":"string"}' : '{"type":"integer"}';
    },
    onUnresolved: (side, _file, _ref, reason) => unresolved.add(`${side}: ${reason}`),
  });
  assert.deepEqual(findings, []);
  assert.deepEqual(loaded, ['schema.json', 'schema.json']);
  assert.deepEqual([...unresolved].sort(), [
    'new: schema base URI declared by $id is unsupported',
    'old: schema base URI declared by $id is unsupported',
  ]);
});

test('reference siblings constrain true schemas and withhold unmodelled intersections', () => {
  const next = contract({ type: 'string' }, {});
  const previous = contract({ $ref: './base.json', type: 'string', 'x-internal': true }, {});
  const unresolved = new Set<string>();
  const options = {
    entryFile: 'openapi.json',
    readDocument: () => 'true',
    onUnresolved: () => assert.fail('Expected a resolved schema'),
  };
  assert.deepEqual(compareOpenApi(previous, next, options), []);
  assert.deepEqual(
    compareOpenApi(previous, contract({ type: 'integer' }, {}), {
      ...options,
      readDocument: () => '{"type":["string","null"]}',
      onUnresolved: (_side, _file, _ref, reason) => unresolved.add(reason ?? ''),
    }),
    [],
  );
  assert.deepEqual([...unresolved], ['schema reference sibling constraints are unsupported']);
});

test('specification extensions leave referenced schema type comparisons intact', () => {
  const document = contract({ $ref: './base.json', 'x-internal': true }, {});
  const findings = compareOpenApi(document, document, {
    entryFile: 'openapi.json',
    readDocument: (side) => (side === 'old' ? '{"type":"number"}' : '{"type":"integer"}'),
    onUnresolved: () => assert.fail('Expected the schema reference to resolve'),
  });
  assert.deepEqual(
    findings.map(({ ruleId, file }) => [ruleId, file]),
    [['api-type-changed', 'base.json']],
  );
});

test('nullable OpenAPI 3.0 responses compare with their OpenAPI 3.1 equivalent', () => {
  const next = contract({}, { type: ['string', 'null'] });
  const previous = (nullable: boolean) => contract({}, { type: 'string', nullable }).replace('"3.1.0"', '"3.0.3"');
  assert.deepEqual(compareOpenApi(previous(true), next), []);
  assert.deepEqual(
    compareOpenApi(previous(false), next).map(({ ruleId }) => ruleId),
    ['api-type-changed'],
  );
});

test('only enum values allowed by an explicit type contribute to type changes', () => {
  const next = contract({ type: 'string', enum: ['ready'] }, {});
  const previous = (values: unknown[]) => contract({ type: ['string', 'null'], enum: values }, {});
  assert.deepEqual(compareOpenApi(previous(['ready']), next), []);
  assert.deepEqual(
    compareOpenApi(previous(['ready', null]), next).map(({ ruleId }) => ruleId),
    ['api-type-changed'],
  );
  assert.deepEqual(
    compareOpenApi(contract({ type: 'number', enum: [1] }, {}), contract({ type: 'integer', enum: [1] }, {})),
    [],
  );
});

test('only shared array and object branches compare their fields', () => {
  const object = { type: 'object', required: ['id'], properties: { id: { type: 'string' } } };
  const array = { type: 'array', items: object };
  const union = { ...array, ...object, type: ['object', 'array'] };
  assert.deepEqual(compareOpenApi(contract(array, union), contract(union, object)), []);
  const missing = { ...union, items: { type: 'object' } };
  assert.match(compareOpenApi(contract(union, union), contract(union, missing))[0].message, /\[\]\.id.*removed/);
});

test('literal dotted and bracketed keys do not collide with nested fields or array items', () => {
  const string = { type: 'string' };
  const integer = { type: 'integer' };
  const object = (properties: Record<string, unknown>) => ({ type: 'object', properties });
  const entries = Object.entries({
    'profile.name': string,
    profile: object({ name: integer }),
    'items[]': object({ id: string }),
    items: { type: 'array', items: object({ id: integer }) },
  });
  const previous = object(Object.fromEntries(entries));
  const reordered = object(Object.fromEntries([...entries].reverse()));
  assert.deepEqual(compareOpenApi(contract(previous, previous), contract(reordered, reordered)), []);

  const changed = object({ ...reordered.properties, 'profile.name': integer });
  const next = contract(reordered, changed);
  const findings = compareOpenApi(contract(previous, previous), next);
  assert.deepEqual(
    findings.map(({ ruleId, line, column }) => [ruleId, line, column]),
    [['api-type-changed', 1, next.lastIndexOf('"profile.name":{') + '"profile.name":'.length + 1]],
  );
});

test('a newly required dotted key at the request root is compared as one property', () => {
  const previous = { type: 'object' };
  const next = { type: 'object', required: ['new.setting'], properties: { 'new.setting': { type: 'string' } } };
  const document = contract(next, {});
  assert.deepEqual(
    compareOpenApi(contract(previous, {}), document).map(({ ruleId, line, column }) => [ruleId, line, column]),
    [['api-required-input', 1, document.lastIndexOf('"new.setting":{') + '"new.setting":'.length + 1]],
  );
});

test('discovery can withhold finding locations after reading both snapshots', () => {
  const entry = contract({ $ref: './shared.json' }, {});
  const seen: string[] = [];
  assert.deepEqual(
    compareOpenApi(entry, entry, {
      entryFile: 'openapi.json',
      readDocument(side, file) {
        seen.push(`${side}:${file}`);
        return side === 'old' ? '{"type":"number"}' : '{"type":"integer"}';
      },
      onUnresolved: () => assert.fail('Expected the schema reference to resolve'),
      reportFindings() {
        assert.deepEqual(seen, ['old:shared.json', 'new:shared.json']);
        return false;
      },
    }),
    [],
  );
});

test('unrestricted items and implicit root constraints keep compatible schemas quiet', () => {
  const unrestricted = { type: 'array' };
  const strings = { type: 'array', items: { type: 'string' } };
  const numbers = { type: 'array', items: { type: 'number' } };
  const before = contract({ type: 'string' }, unrestricted);
  const after = contract({ properties: {} }, strings);
  assert.deepEqual(compareOpenApi(before, after), []);
  assert.equal(compareOpenApi(contract(strings, strings), contract(numbers, numbers)).length, 2);
});

test('referenced parameter schema changes point to the schema file', () => {
  const original = JSON.stringify({
    openapi: '3.1.0',
    paths: {
      '/orders': { get: { parameters: [{ in: 'query', name: 'count', schema: { $ref: './count.json' } }] } },
    },
  });
  const findings = compareOpenApi(original, original, {
    entryFile: 'openapi.json',
    readDocument: (side) =>
      JSON.stringify(side === 'old' ? { type: 'number', enum: [1, 2.5] } : { type: 'integer', enum: [1] }, null, 2),
    onUnresolved: () => assert.fail('Expected a resolved schema'),
  });
  assert.deepEqual(
    findings.map(({ ruleId, file, line, column }) => [ruleId, file, line, column]),
    [
      ['api-type-changed', 'count.json', 2, 11],
      ['api-enum-value-removed', 'count.json', 3, 11],
    ],
  );
});

test('inline and referenced Path Item members retain their operations and source positions', () => {
  const parameters = [{ in: 'query', name: 'filter', required: true }];
  const entry = (item: object) => JSON.stringify({ openapi: '3.1.0', paths: { '/orders': item } });
  const previous = entry({ get: {}, post: {} });
  const next = entry({ get: {}, $ref: './path.json' });
  const options = {
    entryFile: 'openapi.json',
    readDocument: () => JSON.stringify({ post: {}, parameters }, null, 2),
    onUnresolved: () => assert.fail('Expected a resolved Path Item'),
  };
  assert.deepEqual(
    compareOpenApi(previous, next, options).map(({ ruleId, file, line, column }) => [ruleId, file, line, column]),
    [
      ['api-required-input', 'path.json', 4, 5],
      ['api-required-input', 'path.json', 4, 5],
    ],
  );
});

test('compares webhook schemas and reports narrowing even when an input also becomes required', () => {
  const describe = (section: 'paths' | 'webhooks', required: boolean, type: string) => {
    const schema = { type: 'object', required: required ? ['id'] : [], properties: { id: { type } } };
    const post = {
      parameters: [{ in: 'query', name: 'source', required, schema: { type } }],
      requestBody: { content: { 'application/json': { schema } } },
      responses: { 200: { content: { 'application/json': { schema: { type } } } } },
    };
    return JSON.stringify({ openapi: '3.1.0', [section]: { [section === 'paths' ? '/orders' : 'created']: { post } } });
  };
  for (const section of ['paths', 'webhooks'] as const) {
    const before = describe(section, false, 'string');
    const after = describe(section, true, 'integer');
    assert.deepEqual(compareOpenApi(before, before), []);
    const findings = compareOpenApi(before, after);
    assert.equal(findings.filter(({ ruleId }) => ruleId === 'api-type-changed').length, 3);
    assert.equal(findings.filter(({ ruleId }) => ruleId === 'api-required-input').length, 2);
    if (section === 'webhooks') assert.ok(findings.every(({ message }) => message.includes('Webhook POST created')));
  }
});

test('matches only unambiguous template renames after exact path matches', () => {
  const routes = (...names: string[]) =>
    JSON.stringify({ paths: Object.fromEntries(names.map((name) => [`/users/{${name}}`, { get: {} }])) });
  assert.deepEqual(compareOpenApi(routes('id', 'key'), routes('id', 'uuid')), []);
  assert.equal(compareOpenApi(routes('id', 'key'), routes('uuid')).length, 2);
  assert.equal(compareOpenApi(routes('id'), routes('uuid', 'key')).length, 1);
});

test('path parameter renames match by template position and report type changes', () => {
  const doc = (pathKey: string, paramName: string, paramType: string) =>
    JSON.stringify({
      openapi: '3.1.0',
      paths: {
        [pathKey]: {
          get: {
            parameters: [{ in: 'path', name: paramName, required: true, schema: { type: paramType } }],
            responses: { 200: { content: { 'application/json': { schema: { type: 'string' } } } } },
          },
        },
      },
    });
  assert.deepEqual(compareOpenApi(doc('/users/{id}', 'id', 'string'), doc('/users/{userId}', 'userId', 'string')), []);
  assert.deepEqual(
    compareOpenApi(doc('/users/{id}', 'id', 'string'), doc('/users/{userId}', 'userId', 'integer')).map(
      ({ ruleId }) => ruleId,
    ),
    ['api-type-changed'],
  );
  assert.deepEqual(
    compareOpenApi(doc('/users/{id}', 'id', 'string'), JSON.stringify({ openapi: '3.1.0', paths: {} })).map(
      ({ ruleId }) => ruleId,
    ),
    ['api-removed-operation'],
  );
});

test('media-type matching prefers the previous media type when new content adds alternatives ahead of it', () => {
  const before = JSON.stringify({
    openapi: '3.1.0',
    paths: {
      '/orders': {
        post: {
          requestBody: {
            content: { 'application/json': { schema: { type: 'object', properties: { id: { type: 'string' } } } } },
          },
          responses: {
            200: {
              content: { 'application/json': { schema: { type: 'object', properties: { ok: { type: 'boolean' } } } } },
            },
          },
        },
      },
    },
  });
  const withAddedMediaType = JSON.stringify({
    openapi: '3.1.0',
    paths: {
      '/orders': {
        post: {
          requestBody: {
            content: {
              'application/vnd.api+json': {
                schema: { type: 'object', required: ['data'], properties: { data: { type: 'string' } } },
              },
              'application/json': { schema: { type: 'object', properties: { id: { type: 'string' } } } },
            },
          },
          responses: {
            200: {
              content: {
                'application/problem+json': { schema: { type: 'object', properties: { title: { type: 'string' } } } },
                'application/json': { schema: { type: 'object', properties: { ok: { type: 'boolean' } } } },
              },
            },
          },
        },
      },
    },
  });
  assert.deepEqual(compareOpenApi(before, withAddedMediaType), []);

  const changedJson = JSON.stringify({
    openapi: '3.1.0',
    paths: {
      '/orders': {
        post: {
          requestBody: {
            content: {
              'application/vnd.api+json': { schema: { type: 'object', properties: { data: { type: 'string' } } } },
              'application/json': { schema: { type: 'object', properties: { id: { type: 'integer' } } } },
            },
          },
          responses: {
            200: {
              content: {
                'application/problem+json': { schema: { type: 'object', properties: { title: { type: 'string' } } } },
                'application/json': { schema: { type: 'object', properties: { ok: { type: 'boolean' } } } },
              },
            },
          },
        },
      },
    },
  });
  assert.deepEqual(
    compareOpenApi(before, changedJson).map(({ ruleId }) => ruleId),
    ['api-type-changed'],
  );
});

test('a response alternative without a schema does not hide changes to the existing media type', () => {
  const response = (content: Record<string, unknown>) =>
    JSON.stringify({
      openapi: '3.1.0',
      paths: { '/orders': { get: { responses: { 200: { description: 'OK', content } } } } },
    });
  const previousJson = { schema: { type: 'object', properties: { id: { type: 'string' } } } };
  const changedJson = { schema: { type: 'object', properties: { id: { type: 'integer' } } } };
  const before = response({ 'application/json': previousJson });
  const alternative = { 'application/problem+json': {} };

  assert.deepEqual(compareOpenApi(before, response({ ...alternative, 'application/json': previousJson })), []);
  assert.deepEqual(compareOpenApi(before, response({ ...alternative, 'application/json': {} })), []);
  assert.deepEqual(
    compareOpenApi(before, response({ ...alternative, 'application/json': changedJson })).map(({ ruleId }) => ruleId),
    ['api-type-changed'],
  );
});
