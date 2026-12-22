import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findVulnerabilities } from '../../lib/security/deps/osv.js';
import { asResponse } from '../types/osv-fake.js';
import type { TestContext } from 'node:test';
import type { OsvBatchQuery } from '../types/osv-fake.js';
import { tempDirectory } from '../shared/temp-project.js';

function cacheDirectory(context: TestContext) {
  return tempDirectory(context, 'loadwise-improve-cache-');
}

const record = (id: string) => ({ id, summary: id, affected: [] });
const answer = (body: unknown): Response => asResponse({ ok: true, status: 200, json: async () => body });

test('OSV querybatch pages are followed with page_token for the packages that have more', async (context) => {
  const batchBodies: OsvBatchQuery[][] = [];
  async function fetchImpl(input: string | URL | Request, init?: RequestInit): Promise<Response> {
    const url = String(input);
    if (!url.endsWith('/v1/querybatch')) return answer(record(decodeURIComponent(url.split('/v1/vulns/')[1])));
    const { queries }: { queries: OsvBatchQuery[] } = JSON.parse(String(init?.body));
    batchBodies.push(queries);
    const results = queries.map((query) => {
      if (query.package.name !== 'alpha') return {};
      return query.page_token === 'page-2'
        ? { vulns: [{ id: 'GHSA-early' }, { id: 'GHSA-late' }] }
        : { vulns: [{ id: 'GHSA-early' }], next_page_token: 'page-2' };
    });
    return answer({ results });
  }
  const packages = [
    { name: 'alpha', version: '1.0.0' },
    { name: 'beta', version: '2.0.0' },
  ];
  const found = await findVulnerabilities(packages, { fetchImpl, cacheDirectory: cacheDirectory(context) });
  assert.deepEqual(
    found.get('alpha@1.0.0')?.map(({ id }) => id),
    ['GHSA-early', 'GHSA-late'],
  );
  assert.equal(found.has('beta@2.0.0'), false);
  assert.deepEqual(batchBodies[1], [
    { package: { name: 'alpha', ecosystem: 'npm' }, version: '1.0.0', page_token: 'page-2' },
  ]);
});

test('an OSV answer that is not JSON or is null fails with the friendly database message', async (context) => {
  const packages = [{ name: 'alpha', version: '1.0.0' }];
  const notJson = async () =>
    asResponse({
      ok: true,
      status: 200,
      json: async () => {
        throw new SyntaxError('Unexpected token < in JSON');
      },
    });
  const nullBody = async () => answer(null);
  const malformedBatches = [
    { results: [null] },
    { results: [{ vulns: {} }] },
    { results: [{ vulns: [{ id: 7 }] }] },
  ].map((body) => async () => answer(body));
  for (const fetchImpl of [notJson, nullBody, ...malformedBatches]) {
    await assert.rejects(
      findVulnerabilities(packages, { fetchImpl, cacheDirectory: cacheDirectory(context) }),
      /^Error: The OSV vulnerability database returned an unexpected answer/,
    );
  }
});

test('an OSV batch that never stops paging fails instead of looping', async (context) => {
  let batches = 0;
  async function fetchImpl() {
    batches++;
    return answer({ results: [{ vulns: [], next_page_token: `page-${batches}` }] });
  }
  await assert.rejects(
    findVulnerabilities([{ name: 'alpha', version: '1.0.0' }], { fetchImpl, cacheDirectory: cacheDirectory(context) }),
    /kept paging/,
  );
  assert.equal(batches, 100);
});
