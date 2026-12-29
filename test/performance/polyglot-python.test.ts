import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { checkPolyglot } from '../../lib/performance/polyglot.js';
import type { FileMap } from '../types/project-files.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';

function fixture(context: TestContext, files: FileMap) {
  const directory = tempDirectory(context, 'perfcheck polyglot python ');
  for (const [name, content] of Object.entries(files)) fs.writeFileSync(path.join(directory, name), content);
  return directory;
}

async function findingsFor(context: TestContext, files: FileMap) {
  const { findings } = await checkPolyglot([fixture(context, files)]);
  return findings.map(({ ruleId, line }) => [ruleId, line]);
}

test('Python fixed regex flags follow the actual module binding', nativeOnly, async (context) => {
  const found = await findingsFor(context, {
    'flags.py': `import re as regex
def run(rows):
    for row in rows:
        regex.compile("a", regex.I | regex.M)
        regex.compile("b", flags=regex.I)
        regex.compile("c", re)
        regex.compile("d", 1 if True else 2)
        regex.compile("e", regex.I())
`,
  });
  assert.deepEqual(found, [
    ['python-fixed-regex-in-loop', 4],
    ['python-fixed-regex-in-loop', 5],
  ]);
});

test(
  'python-sync-requests-in-async reports blocking requests calls directly inside async def',
  nativeOnly,
  async (context) => {
    const found = await findingsFor(context, {
      'client.py': `import requests

async def fetch(url):
    requests.get(url)
    def helper():
        requests.post(url)
    return helper

def sync_fetch(url):
    requests.get(url)
`,
    });
    assert.deepEqual(found, [['python-sync-requests-in-async', 4]]);
  },
);

test(
  'regression: python-sync-requests-in-async requires module import and ignores shadowed requests receivers',
  nativeOnly,
  async (context) => {
    const found = await findingsFor(context, {
      'imported.py': `import requests

async def bad(url):
    requests.get(url)

async def shadowed(requests, url):
    requests.get(url)

async def reassigned(url):
    requests = {}
    requests.get(url)

async def destructured(url):
    requests, other = {}, None
    requests.get(url)

async def attribute_target(holder, url):
    holder.requests, other = {}, None
    requests.get(url)

def unrelated_helper(requests):
    return requests

async def still_bad(items, url):
    items.get(url)
    requests.post(url)

async def loop_shadowed(items, url):
    for requests in items:
        requests.get(url)

async def loop_tuple_shadowed(pairs, url):
    for requests, _ in pairs:
        requests.get(url)
`,
      'aliased_shadow.py': `import requests
import other as requests

async def fetch(url):
    requests.get(url)
`,
      'no_import.py': `async def dict_param(requests, url):
    requests.get(url)
`,
    });
    assert.deepEqual(found, [
      ['python-sync-requests-in-async', 4],
      ['python-sync-requests-in-async', 19],
      ['python-sync-requests-in-async', 26],
    ]);
  },
);

test(
  'python-blocking-sleep-in-async reports time.sleep only directly inside async def',
  nativeOnly,
  async (context) => {
    const found = await findingsFor(context, {
      'slow.py': `import time

async def wait():
    time.sleep(1)
    def helper():
        time.sleep(1)
    return helper

def sync_wait():
    time.sleep(1)
`,
      'untracked.py': `async def wait(time):
    time.sleep(1)
`,
    });
    assert.deepEqual(found, [['python-blocking-sleep-in-async', 4]]);
  },
);

test(
  'python-fixed-regex-in-loop reports literal re.compile calls directly in loop bodies',
  nativeOnly,
  async (context) => {
    const found = await findingsFor(context, {
      'loop.py': `import re

def scan(values):
    cached = re.compile("ab")
    for value in values:
        re.compile("ab")
        re.compile(value)
        cached.match(value)
        deferred = lambda: re.compile("x")
        def nested():
            re.compile("y")
    while values:
        re.compile(r"cd")
    re.compile("outside")
`,
      'no_import.py': `def scan(values, re):
    for value in values:
        re.compile("ab")
`,
    });
    assert.deepEqual(found, [
      ['python-fixed-regex-in-loop', 6],
      ['python-fixed-regex-in-loop', 13],
    ]);
  },
);

test(
  'regression: python-fixed-regex-in-loop catches constant flags and ignores dynamic options',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'flags.py': `import re

def scan(values, dynamic_flags):
    for value in values:
        re.compile("abc")
        re.compile("abc", re.IGNORECASE)
        re.compile("abc", re.IGNORECASE | re.MULTILINE)
        re.compile("abc", flags=re.IGNORECASE)
        re.compile("abc", dynamic_flags)
        re.compile("abc", flags=dynamic_flags)
        re.compile(f"^{value}$", re.IGNORECASE)
        re.compile(f"^{value}$")
        re.compile("abc", re.I)
`,
    });
    const { findings } = await checkPolyglot([directory]);
    assert.deepEqual(
      findings.map(({ ruleId, line }) => [ruleId, line]),
      [
        ['python-fixed-regex-in-loop', 5],
        ['python-fixed-regex-in-loop', 6],
        ['python-fixed-regex-in-loop', 7],
        ['python-fixed-regex-in-loop', 8],
        ['python-fixed-regex-in-loop', 13],
      ],
    );
    assert.match(findings[0].message, /Python caches recently compiled patterns/);
  },
);

test(
  'python async blocking rules skip calls wrapped in lambdas for run_in_executor and to_thread',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'svc.py': `import asyncio, requests, time
async def fetch(url):
    loop = asyncio.get_running_loop()
    return await loop.run_in_executor(None, lambda: requests.get(url, timeout=5))

async def fetch_thread(url):
    return await asyncio.to_thread(lambda: requests.get(url, timeout=5))

async def nap():
    await asyncio.to_thread(lambda: time.sleep(1))

async def direct(url):
    time.sleep(1)
    return requests.get(url, timeout=5)
`,
    });
    const { findings } = await checkPolyglot([directory]);
    assert.deepEqual(
      findings.map(({ ruleId, line }) => [ruleId, line]),
      [
        ['python-blocking-sleep-in-async', 13],
        ['python-sync-requests-in-async', 14],
      ],
    );
  },
);
