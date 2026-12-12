import assert from 'node:assert/strict';
import test from 'node:test';
import { filterColumns } from '../../lib/performance/db/plan-estimates.js';
import { maskSqlLiteralsAndComments } from '../../lib/performance/orm/row-sources.js';
import { joinPaths } from '../../lib/performance/request/nest-route-prefixes.js';
import { sqliteTokens } from '../../lib/performance/sql/sqlite-tokens.js';

test('route joining strips only segment boundaries and retains the root', () => {
  assert.equal(joinPaths('///', '/'), '/');
  assert.equal(joinPaths('//api//', '///', '/hooks//event////'), '/api/hooks//event');
});

test('SQLite brackets preserve offsets, nested openers and SQL after an unmatched opener', () => {
  const sql = "SELECT '[x]', [a[b], [`FROM`;";
  const tokens = [...sqliteTokens(sql)];
  assert.equal(tokens.map(({ text }) => text).join(''), sql);
  assert.deepEqual(
    tokens.filter(({ identifier }) => identifier).map(({ text, offset }) => [text, offset]),
    [
      ['[a[b]', sql.indexOf('[a')],
      ['`FROM`', sql.indexOf('`')],
    ],
  );
  assert.equal(tokens.find(({ punctuation }) => punctuation === '[')?.offset, sql.lastIndexOf('['));
  assert.equal(maskSqlLiteralsAndComments('[a[b] [`FROM`'), '"" [""');
});

test('plan filters distinguish quoted columns, array casts and wrapped expressions', () => {
  assert.deepEqual(filterColumns('((("a""b")::numeric(10, 2) >= 2) AND (ids)::integer[] = $1 AND lower(email) = $2)'), {
    equality: ['ids'],
    range: ['a"b'],
  });
});
