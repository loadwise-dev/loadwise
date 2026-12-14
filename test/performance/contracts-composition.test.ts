import assert from 'node:assert/strict';
import test from 'node:test';
import { compareGraphql } from '../../lib/performance/contracts/graphql.js';
import { compareOpenApi } from '../../lib/performance/contracts/openapi.js';

test('an escaped triple quote inside a GraphQL description does not end the block string', () => {
  const schema = String.raw`"""An escaped \""" delimiter
in a description"""
type Query { id: ID name: String }`;
  const findings = compareGraphql(schema, schema.replace('name: String', ''));
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 3);
});

test('metadata in either allOf position preserves request type and enum restrictions', () => {
  function document(id: string, states: string[], reverse: boolean) {
    const parts = [
      { properties: { id: { type: id }, state: { type: 'string', enum: states } } },
      { properties: { id: { description: 'key' }, state: { description: 'state' } } },
    ];
    const schema = { allOf: reverse ? parts.reverse() : parts };
    const requestBody = { content: { 'application/json': { schema } } };
    return JSON.stringify({ openapi: '3.1.0', paths: { '/orders': { post: { requestBody } } } });
  }
  for (const reverse of [false, true]) {
    const previous = document('integer', ['a', 'b'], reverse);
    const current = document('string', ['a'], reverse);
    assert.deepEqual(
      compareOpenApi(previous, current)
        .map(({ ruleId }) => ruleId)
        .sort(),
      ['api-enum-value-removed', 'api-type-changed'],
    );
  }
});
