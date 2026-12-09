import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

const native = process.env.PERF_CHECK_TEST_NATIVE === '1' ? await import('../native-fixture.js') : undefined;
const httpRule = 'sequential-http-in-loop';

// superagent's request builder is thenable, so `await superagent.get(url)` waits for the response.
const superagentFiles = {
  'node_modules/superagent/index.d.ts': `
    declare namespace request {
      interface Request extends Promise<{ body: unknown }> { set(field: string, value: string): Request }
    }
    interface Agent {
      get(url: string): request.Request;
      post(url: string): request.Request;
    }
    declare const request: {
      agent(): Agent;
      (method: string, url: string): request.Request;
      get(url: string): request.Request;
      post(url: string): request.Request;
      del(url: string): request.Request;
    };
    export = request;`,
};

function httpLines(source: string): number[] {
  return (native?.lint ?? lint)(source, superagentFiles)
    .filter((finding) => finding.ruleId === httpRule)
    .map((finding) => finding.line ?? 0);
}

test('awaited superagent requests in a loop are reported', () => {
  const source = `import superagent from 'superagent';
import request = require('superagent');
export async function run(urls: string[]) {
  for (const url of urls) { await superagent.get(url); }
  for (const url of urls) { await request.post(url).set('Accept', 'application/json'); }
  for (const url of urls) { await request('GET', url); }
  for (const url of urls) { await superagent.del(url); }
}`;
  assert.deepEqual(httpLines(source), [4, 5, 6, 7]);
});

test('superagent requests started together, paged by cursor, or on a local look-alike stay quiet', () => {
  const source = `import superagent from 'superagent';
export async function run(urls: string[]) {
  await Promise.all(urls.map((url) => superagent.get(url)));
  let next: string | undefined = urls[0];
  while (next) { const response = await superagent.get(next); next = response.body as string | undefined; }
  const client = { get: async (url: string) => url };
  for (const url of urls) { await client.get(url); }
}`;
  assert.deepEqual(httpLines(source), []);
});

test('fresh SuperAgent agents report while a shared cookie jar keeps the loop quiet', () => {
  const source = `import superagent from 'superagent';
export async function run(urls: string[]) {
  const client = superagent.agent();
  for (const url of urls) { await client.get(url); }
  for (const url of urls) { await superagent.agent().post(url); }
  for (const url of urls) {
    const perItem = superagent.agent();
    await perItem.get(url);
  }
  await Promise.all(urls.map(url => client.get(url)));
  const lookalike = { agent: () => ({ get: async (url: string) => url }) };
  for (const url of urls) { await lookalike.agent().get(url); }
}`;
  assert.deepEqual(httpLines(source), [5, 8]);
});

test('recognizes typed SuperAgent receivers from superagent packages', () => {
  const files = {
    'node_modules/superagent/index.d.ts': `export interface SuperAgent<T = unknown> {
      get(url: string): Promise<T>;
    }
    declare const request: {
      agent(): SuperAgent;
    };
    export = request;`,
  };
  const source = `import superagent from 'superagent';
export async function fetchAll(urls: string[]) {
  for (const url of urls) {
    const client = superagent.agent();
    await client.get(url);
  }
}`;
  const findings = (native?.lint ?? lint)(source, files)
    .filter((finding) => finding.ruleId === httpRule)
    .map((finding) => finding.line);
  assert.deepEqual(findings, [5]);
});

test('destructured cursor updates with fresh SuperAgent agents stay quiet while independent requests report', () => {
  const source = `import superagent from 'superagent';
export async function run(start: string, urls: string[]) {
  let next: string | undefined = start;
  while (next) {
    const client = superagent.agent();
    const response = await client.get(next);
    ({ next } = { next: response.body as string | undefined });
  }
  let page: string | undefined = start;
  while (page) {
    const client = superagent.agent();
    const response = await client.get(page);
    [page] = [response.body as string | undefined];
  }
  for (const url of urls) {
    const client = superagent.agent();
    await client.get(url);
  }
}`;
  assert.deepEqual(httpLines(source), [17]);
});

test('default SuperAgent binding, named agent() import, and fresh let agents report in loops', () => {
  const files = {
    'node_modules/superagent/index.d.ts': `export interface SuperAgent<T = unknown> {
      get(url: string): Promise<T>;
    }
    declare const request: SuperAgent & {
      agent(): SuperAgent;
    };
    export const agent: () => SuperAgent;
    export default request;`,
  };
  const source = `import superagent, { agent } from 'superagent';
export async function fetchAll(urls: string[]) {
  for (const url of urls) { await superagent.get(url); }
  for (const url of urls) { await agent().get(url); }
  for (const url of urls) {
    let client = superagent.agent();
    await client.get(url);
  }
}`;
  const findings = (native?.lint ?? lint)(source, files)
    .filter((finding) => finding.ruleId === httpRule)
    .map((finding) => finding.line);
  assert.deepEqual(findings, [3, 4, 7]);
});

test('member cursors and captured agent writes keep loops quiet while independent requests report', () => {
  const source = `import superagent from 'superagent';
export async function run(state: { next?: string }, urls: string[]) {
  while (state.next) {
    const client = superagent.agent();
    const response = await client.get(state.next);
    state.next = String(response.body);
  }
  for (const url of urls) {
    const client = superagent.agent();
    await client.get(url);
  }
}
export async function shared(urls: string[]) {
  const sharedAgent = superagent.agent();
  for (const url of urls) {
    let client = superagent.agent();
    (() => {
      client = sharedAgent;
    })();
    await client.get(url);
  }
}
export async function items(entries: { url: string; attempts: number }[]) {
  for (const entry of entries) {
    entry.attempts = 1;
    const client = superagent.agent();
    await client.get(entry.url);
  }
}`;
  assert.deepEqual(httpLines(source), [10, 27]);
});

test('a cursor carried on a request-builder call keeps the loop quiet while independent items report', () => {
  const source = `import superagent from 'superagent';
export async function run(endpoint: string, start: string | undefined, urls: string[]) {
  let next: string | undefined = start;
  while (next) {
    const client = superagent.agent();
    const response = await client.get(endpoint).set('X-Cursor', next);
    next = String(response.body);
  }
  for (const url of urls) {
    const client = superagent.agent();
    await client.get(url).set('Accept', 'application/json');
  }
}`;
  assert.deepEqual(httpLines(source), [11]);
});

test('a let receiver assigned a fresh agent every iteration reports while shared reassignment stays quiet', () => {
  const source = `import superagent from 'superagent';
export async function run(urls: string[]) {
  let client = superagent.agent();
  for (const url of urls) {
    client = superagent.agent();
    await client.get(url);
  }
  const shared = superagent.agent();
  let reused = shared;
  for (const url of urls) {
    reused = shared;
    await reused.get(url);
  }
}`;
  assert.deepEqual(httpLines(source), [6]);
});

test('a destructured receiver write back to the shared agent keeps the loop quiet', () => {
  const source = `import superagent from 'superagent';
export async function run(urls: string[]) {
  const shared = superagent.agent();
  let client = shared;
  for (const url of urls) {
    client = superagent.agent();
    ({ client } = { client: shared });
    await client.get(url);
  }
}`;
  assert.deepEqual(httpLines(source), []);
});

test('a fresh-agent assignment that contains the request does not establish freshness', () => {
  const files = {
    'node_modules/superagent/index.d.ts': `
      declare namespace request {
        interface Request extends Promise<{ body: unknown; text: string }> { set(field: string, value: string): Request }
      }
      interface Agent {
        get(url: string): request.Request;
      }
      declare const request: {
        agent(options?: { ca?: string }): Agent;
        get(url: string): request.Request;
      };
      export = request;`,
  };
  const source = `import superagent from 'superagent';
export async function run(urls: string[]) {
  let client = superagent.agent();
  for (const url of urls) {
    client = superagent.agent({ ca: (await client.get(url)).text });
  }
}`;
  const findings = (native?.lint ?? lint)(source, files)
    .filter((finding) => finding.ruleId === httpRule)
    .map((finding) => finding.line ?? 0);
  assert.deepEqual(findings, []);
});

test('a member write on a per-item fresh object leaves independent requests reported', () => {
  const source = `import superagent from 'superagent';
export async function run(urls: string[]) {
  for (const url of urls) {
    const options: { token?: string } = {};
    options.token = 'token';
    await superagent.get(url).set('Authorization', options.token ?? '');
  }
}`;
  assert.deepEqual(httpLines(source), [6]);
});

test('a shadowing per-item object cannot hide independent requests', () => {
  const source = `import superagent from 'superagent';
export async function run(state: { next?: string }, urls: string[]) {
  while (state.next) {
    const shadow = { next: 'fixed' };
    shadow.next = 'constant';
    await superagent.get(shadow.next);
  }
}`;
  assert.deepEqual(httpLines(source), [6]);
});

test('a write to a shadowing local does not hide an independent request', () => {
  const source = `import superagent from 'superagent';
export async function run(start: string, urls: string[]) {
  const next = start;
  for (const url of urls) {
    {
      let next: string | undefined;
      next = start;
      void next;
    }
    await superagent.get(url).set('X-Cursor', next);
  }
}`;
  // The loop never reassigns the outer `next`, so the requests stay independent.
  assert.deepEqual(httpLines(source), [10]);
});

test('a nested member of a shared object on a fresh per-iteration root stays loop-carried', () => {
  const source = `import superagent from 'superagent';
export async function run(state: { token: string }, urls: string[]) {
  for (const url of urls) {
    const options = { session: state };
    const response = await superagent.get(url).set('Authorization', options.session.token);
    options.session.token = String(response.body);
  }
}`;
  // `options` is fresh, but `options.session` is shared, so the write carries into the next request.
  assert.deepEqual(httpLines(source), []);
  const fresh = `import superagent from 'superagent';
export async function run(urls: string[]) {
  for (const url of urls) {
    const options = { session: { token: '' } };
    const response = await superagent.get(url).set('Authorization', options.session.token);
    options.session.token = String(response.body);
  }
}`;
  // A nested object allocated in the loop is fresh, so the write stays per-iteration.
  assert.deepEqual(httpLines(fresh), [5]);
});
