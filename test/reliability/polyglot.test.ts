import assert from 'node:assert/strict';
import childProcess, { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { checkPolyglot } from '../../lib/performance/polyglot.js';
import { runPolyglot } from '../../lib/performance/polyglot-command.js';
import { polyglotRules } from '../../lib/shared/rules/reliability/rule-ids.js';
import type { FileMap } from '../types/project-files.js';
import { tempProject } from '../shared/temp-project.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { packagePath } from '../../lib/shared/package-root.js';

function fixture(context: TestContext, files: FileMap): string {
  return tempProject(context, files, { isolate: false, prefix: 'loadwise rel polyglot ' });
}

async function reliabilityIds(directory: string): Promise<string[]> {
  const scan = await checkPolyglot([directory], 'reliability');
  return scan.findings.map((finding) => `${path.basename(finding.file)}:${finding.line}:${finding.ruleId}`);
}

const rulesDirectory = packagePath('polyglot/reliability/rules');

test('request timeout evidence uses the exact module in a multi-module import', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'requests_client.py': `import os, requests
requests.get(url)
os.get(url)
requests.get(url, timeout=1)
`,
    'other.py': `import os, vendor.requests
requests.get(url)
`,
  });
  assert.deepEqual(await reliabilityIds(directory), ['requests_client.py:2:python-requests-without-timeout']);
});

test('C# Task waits recognize global and namespace imports and blocking overloads', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Global.cs': `global using System.Threading.Tasks;
class Reader {
    async Task Read(Task task) {
        task.Wait(100);
        task.GetAwaiter().GetResult();
        task.Wait(0);
        task.Wait(TimeSpan.Zero);
        await task;
        task.GetAwaiter().GetResult();
    }
}
`,
    'Scoped.cs': `namespace Scoped {
  using System.Threading.Tasks;
  class Reader {
    async Task Read(Task task) {
        task.Wait();
        await task;
    }
  }
}
namespace Other {
  class Reader {
    async System.Threading.Tasks.Task Read(Task task) {
        task.Wait();
        await System.Threading.Tasks.Task.Yield();
    }
  }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Global.cs:4:csharp-sync-task-wait-in-async',
    'Global.cs:5:csharp-sync-task-wait-in-async',
    'Scoped.cs:5:csharp-sync-task-wait-in-async',
  ]);
});

test('Python defaults follow nested control flow and broad catches ignore comments', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'service.py': `def collect(values=[], entries={}):
    if active:
        values.append(1)
    for item in items:
        entries[item] = 1
    try:
        values.clear()
    except Exception:
        pass  # intentionally empty
    with lock:
        values.pop()
    try:
        run()
    except Exception:
        log()
        pass
    def nested(values):
        values.clear()
    entries = {}
    if enabled:
        entries.clear()
    for values in groups:
        values.append(2)
    with store as values:
        values.clear()
    try:
        run()
    except Exception as values:
        values.clear()
values = []
def independent(values=[]):
    if active:
        values.append(3)
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'service.py:3:python-mutated-mutable-default',
    'service.py:5:python-mutated-mutable-default',
    'service.py:7:python-mutated-mutable-default',
    'service.py:8:python-swallowed-exception',
    'service.py:11:python-mutated-mutable-default',
    'service.py:33:python-mutated-mutable-default',
  ]);
});

test('derived return values do not transfer resource ownership', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Read.java': `class Read {
  String read(String file) throws Exception {
    BufferedReader reader = new BufferedReader(new FileReader(file));
    return reader.readLine();
  }
  FileReader open(String file) throws Exception {
    FileReader reader = new FileReader(file);
    return (reader);
  }
}
`,
    'Read.cs': `class Read {
  long ReadSize(string path) {
    var stream = new FileStream(path, FileMode.Open);
    return stream.Length;
  }
  FileStream Open(string path) {
    var stream = new FileStream(path, FileMode.Open);
    return (stream);
  }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Read.cs:3:csharp-disposable-without-using',
    'Read.java:3:java-resource-without-try',
  ]);
});

test('every reliability polyglot rule id is registered and every registered id has a rule', () => {
  const declared = fs
    .readdirSync(rulesDirectory)
    .filter((name) => name.endsWith('.yml') && name !== 'input.yml')
    .flatMap((name) => [...fs.readFileSync(path.join(rulesDirectory, name), 'utf8').matchAll(/^id: (\S+)$/gm)])
    .map((match) => match[1]);
  assert.deepEqual([...declared].sort(), [...polyglotRules].sort());
});

test('Python rules flag bare and swallowed exceptions and keep expected control flow', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'service.py': `def run(items):
    try:
        work()
    except:
        pass
    try:
        work()
    except Exception:
        pass
    try:
        work()
    except (OSError, Exception):
        ...
    try:
        import ujson
    except ImportError:
        pass
    try:
        work()
    except ValueError as error:
        log(error)
    try:
        work()
    except StopIteration:
        pass
`,
    'test_service.py': `def test_it():
    try:
        work()
    except:
        pass
`,
    'tests/helper.py': `def helper():
    try:
        work()
    except ValueError:
        pass
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'service.py:4:python-bare-except',
    'service.py:8:python-swallowed-exception',
    'service.py:12:python-swallowed-exception',
  ]);
  assert.deepEqual((await checkPolyglot([directory])).findings, []);
});

test(
  'Python broad catches inspect exception types without counting aliases or comments',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'handlers.py': `try:
    fetch()
except ValueError as Exception:
    pass
except (OSError, EOFError) as BaseException:
    pass
except (
    KeyError,  # Exception handled locally
    IndexError,
):
    pass
except (ValueError, Exception) as error:
    pass
except BaseException as error:
    ...
except builtins.Exception:
    pass
except vendor.Exception:
    pass
except (vendor.BaseException, LookupError) as exc:
    pass
except (builtins.BaseException, ValueError) as exc:
    pass
`,
    });
    assert.deepEqual(
      await reliabilityIds(directory),
      [12, 14, 16, 22].map((line) => `handlers.py:${line}:python-swallowed-exception`),
    );
  },
);

test('Python mutable defaults are reported only when their parameter is mutated', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'service.py': `def append(items=[]):
    items.append(1)
    return items

def update(mapping={}):
    mapping['key'] = 1

def discard(values={1, 2}):
    values.discard(2)

def reassign(items=[]):
    items = []
    items.append(1)

def defer(items=[]):
    def inner():
        items.append(1)
    return inner

def fresh(items=None):
    items = [] if items is None else items
    items.append(1)

def immutable(items=()):
    return items + (1,)
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'service.py:2:python-mutated-mutable-default',
    'service.py:6:python-mutated-mutable-default',
    'service.py:9:python-mutated-mutable-default',
  ]);
});

test(
  'Python mutable defaults named as caches are deliberate, other names are reported',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'caches.py': `def fib(n, memo={}):
    memo[n] = n

def lookup(key, cache={}):
    cache.setdefault(key, 1)

def private(key, _cache={}):
    _cache[key] = 1

def private_memo(key, _memo={}):
    _memo[key] = 1

def prefixed(key, memo_results={}):
    memo_results[key] = 1

def suffixed(key, result_cache={}):
    result_cache[key] = 1

def walk(node, seen={}):
    seen[node] = True

def visit(node, visited=[]):
    visited.append(node)

def similar(key, memory={}):
    memory[key] = 1

def cached(key, cached_values={}):
    cached_values[key] = 1
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'caches.py:20:python-mutated-mutable-default',
      'caches.py:23:python-mutated-mutable-default',
      'caches.py:26:python-mutated-mutable-default',
      'caches.py:29:python-mutated-mutable-default',
    ]);
  },
);

test(
  'Python mutable default review follows unpacking and only guaranteed loop rebinds',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'assignment-chain.py': `def collect(items=[]):
    another = items = []
    items.append(1)
`,
      'assignment-conditional.py': `def collect(condition, items=[]):
    if condition:
        items = []
    items.append(1)
`,
      'loop-empty.py': `def collect(items=[]):
    for items in []:
        pass
    items.append(1)
`,
      'loop-unknown.py': `def collect(values, items=[]):
    for items in values:
        pass
    items.append(1)
`,
      'loop-splat.py': `def collect(values, items=[]):
    for items in [*values]:
        pass
    items.append(1)
`,
      'loop-assigned.py': `def collect(items=[]):
    for items in [[]]:
        pass
    items.append(1)
`,
      'unpack.py': `def collect(items=[]):
    (count, [items, other]) = (0, [[], 1])
    items.append(1)
`,
      'unpack-subscript.py': `def collect(items=[0]):
    items[0], count = 1, 0
    items.append(1)
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'assignment-conditional.py:4:python-mutated-mutable-default',
      'loop-empty.py:4:python-mutated-mutable-default',
      'loop-splat.py:4:python-mutated-mutable-default',
      'loop-unknown.py:4:python-mutated-mutable-default',
      'unpack-subscript.py:2:python-mutated-mutable-default',
      'unpack-subscript.py:3:python-mutated-mutable-default',
    ]);
  },
);

test('Python annotations and unpacking target order distinguish actual default writes', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'annotation.py': `def annotate(mapping={}):
    mapping['key']: int
    mapping['key']: int = 1

def annotate_parameter(items=[0]):
    items: list[int]
    items[0] = 1

def rebind_before_subscript(items=[0]):
    items = [0]
    items[0] = 1
`,
    'unpack-order.py': `def new_list_first(items=[0]):
    items, items[0] = [0], 1

def write_first(items=[0]):
    items[0], items = 1, [0]

def nested_write_to_new_list(items=[0]):
    items, [count, items[0]] = [0], [0, 1]

def nested_new_list_before_write(items=[0]):
    [items, count], items[0] = [[0], 0], 1

def nested_write_before_new_list(items=[0]):
    [items[0], count], items = [1, 0], [0]
`,
    'assignment-value.py': `def new_list_in_value(items=[0]):
    items[0] = (items := [1])[0] + 1

def new_list_in_unpacking_value(items=[0]):
    items[0], count = (items := [1])[0], 0

def ordinary_write(items=[0]):
    items[0] = 2

def unrelated_name(items=[0]):
    items[0] = (count := 2)

def lambda_body_binds_locally(items=[0]):
    items[0] = lambda: (items := [1])

def lambda_default_rebinds_eagerly(items=[0]):
    items[0] = lambda value=(items := [1]): value
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'annotation.py:3:python-mutated-mutable-default',
    'annotation.py:7:python-mutated-mutable-default',
    'assignment-value.py:8:python-mutated-mutable-default',
    'assignment-value.py:11:python-mutated-mutable-default',
    'assignment-value.py:14:python-mutated-mutable-default',
    'unpack-order.py:5:python-mutated-mutable-default',
    'unpack-order.py:14:python-mutated-mutable-default',
  ]);
});

test(
  'Go discarded errors distinguish lookup failures, pipe handles and multiple expressions',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'lookup.go': `package app
import "io"
import "net"
import "os"
func lookups() {
    port, _ := net.LookupPort("tcp", "http")
    names, _ := net.LookupAddr("127.0.0.1")
    port, _ = net.LookupPort("tcp", "smtp")
    reader, _ := io.Pipe()
    client, _ := net.Pipe()
    home, _ := os.LookupEnv("HOME")
    pid, _ := os.Getpid(), true
    pid, _ = 0, os.Getpid()
    info, _ := /* check later */ os.Stat("file")
    read, write, _ := os.Pipe()
    use(port, names, reader, client, home, pid, info, read, write)
}
`,
      'results.go': `package app
import ("database/sql"; "encoding/json"; "os")
func collect(rows *sql.Rows, path string, value any) {
    first, _ := path, os.WriteFile(path, nil, 0644)
    first, _ = path, json.Unmarshal(nil, value)
    first, _ = path, rows.Scan(value)
    err, _ := os.WriteFile(path, nil, 0644), true
    err, _ = json.Unmarshal(nil, value), os.Getpid()
    err, _ = rows.Scan(value), true
    use(first, err)
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      ...[6, 7, 8, 14, 15].map((line) => `lookup.go:${line}:go-error-discarded`),
      ...[4, 5, 6].map((line) => `results.go:${line}:go-error-discarded`),
    ]);
  },
);

test('Go raw import paths preserve HTTP, SQL and discarded-result checks', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'raw.go': `package app
import \`encoding/json\`
import \`os\`
import \`net/http\`
import \`io\`
import \`database/sql\`
func read(request *http.Request) ([]byte, error) {
    response, err := http.Get(url)
    if err != nil { return nil, err }
    return io.ReadAll(response.Body)
}
func query(db *sql.DB) (int, error) {
    rows, err := db.Query("SELECT value FROM items")
    if err != nil { return 0, err }
    count := 0
    for rows.Next() { count++ }
    return count, nil
}
func save(row *sql.Row) {
    _ = row.Scan(&item)
    _ = json.Unmarshal(text, &item)
    _ = os.WriteFile(path, text, 0600)
}
`,
    'alias.go': `package app
import web \`net/http\`
func fetch(request *web.Request) {
    web.Get(url)
}
`,
  });
  assert.deepEqual((await reliabilityIds(directory)).sort(), [
    'alias.go:4:go-http-call-without-deadline',
    'raw.go:13:go-sql-rows-unchecked-err',
    'raw.go:20:go-error-discarded',
    'raw.go:21:go-error-discarded',
    'raw.go:22:go-error-discarded',
    'raw.go:8:go-http-call-without-deadline',
    'raw.go:8:go-http-response-body-not-closed',
  ]);
});

test('Go SQL checks distinguish exhaustion from a break that exits the rows loop', nativeOnly, async (context) => {
  function iteration(body: string, result = 'count, nil'): string {
    return `package store
import \`database/sql\`
func scan(db *sql.DB) (int, error) {
    rows, err := db.Query("SELECT value FROM items")
    if err != nil { return 0, err }
    defer rows.Close()
    count := 0
    for rows.Next() {
        count++
        ${body}
    }
    return ${result}
}
`;
  }
  const directory = fixture(context, {
    'constant.go': iteration('inspect(count)', '1, nil'),
    'nested.go': iteration('for _, field := range fields { if field == skip { break } }'),
    'switch.go': iteration('switch count { case 1: break }'),
    'early.go': iteration('if count > limit { break }'),
    'failure.go': iteration('for _, field := range fields { if field == skip { return count, nil } }'),
    'checked.go': iteration('inspect(count)', 'count, rows.Err()'),
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'constant.go:4:go-sql-rows-unchecked-err',
    'nested.go:4:go-sql-rows-unchecked-err',
    'switch.go:4:go-sql-rows-unchecked-err',
  ]);
});

test('Go rules flag discarded errors and early defers, not tests or defers', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'main.go': `package demo

import (
	"os"
	"strconv"
)

func run(file *os.File, values map[string]int, name string) {
	number, _ := strconv.Atoi(name)
	_ = file.Close()
	_ = file.Sync()
	count, _ := values[name]
	value, _ := os.LookupEnv("HOME")
	_ = number + count
	_ = value
	defer file.Close()
}

func open(path string) error {
	handle, err := os.Open(path)
	defer handle.Close()
	if err != nil {
		return err
	}
	other, err := os.Open(path)
	if err != nil {
		return err
	}
	defer other.Close()
	return nil
}

func fetch(u string, db *sql.DB) error {
	resp, err := http.Get(u)
	defer resp.Body.Close()
	if err != nil {
		return err
	}
	rows, err := db.Query("x")
	defer rows.Close()
	reqResp, reqErr := http.Get(u)
	defer reqResp.Body.Close()
	if reqErr != nil {
		return reqErr
	}
	ignoredResp, _ := http.Get(u)
	defer ignoredResp.Body.Close()
	checkedResp, checkedErr := http.Get(u)
	if checkedErr != nil {
		return checkedErr
	}
	defer checkedResp.Body.Close()
	cachedResp, found := cache[u]
	defer cachedResp.Body.Close()
	_ = found
	return err
}
`,
    'main_test.go': `package demo

import "os"

func helper(file *os.File) {
	_ = file.Close()
	handle, err := os.Open("x")
	defer handle.Close()
	_ = err
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'main.go:9:go-error-discarded',
    'main.go:11:go-error-discarded',
    'main.go:35:go-defer-before-error-check',
    'main.go:40:go-defer-before-error-check',
    'main.go:42:go-defer-before-error-check',
    'main.go:46:go-error-discarded',
  ]);
  assert.deepEqual((await checkPolyglot([directory])).findings, []);
});

test(
  'direct Python requests and Go HTTP handlers report missing request timeout policy',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'outbound.py': `import requests as req
import requests

def raw(url):
    first = req.get(url)
    second = requests.post(url, timeout=2)
    streaming = req.get(url, stream=True)
    return first, second, streaming

def wrapped(url, **options):
    return req.get(url, **options)

def shadowed(req, url):
    return req.get(url)
`,
      'outbound.go': `package example
import outbound "net/http"
func handler(w outbound.ResponseWriter, r *outbound.Request) {
    response, err := outbound.Get("https://example.test/")
    if err == nil { response.Body.Close() }
    request, _ := outbound.NewRequestWithContext(r.Context(), "GET", "https://example.test/", nil)
    outbound.DefaultClient.Do(request)
}
func unrelated(url string) {
    outbound.Get(url)
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'outbound.go:4:go-http-call-without-deadline',
      'outbound.py:5:python-requests-without-timeout',
    ]);

    const args = [packagePath('dist/bin/loadwise.js'), 'rel', 'polyglot', directory, '--json'];
    const defaultReport = spawnSync(process.execPath, args, { encoding: 'utf8' });
    assert.equal(defaultReport.status, 0, defaultReport.stderr);
    assert.deepEqual(JSON.parse(defaultReport.stdout).findings, []);
    assert.equal(JSON.parse(defaultReport.stdout).contextualFindingCount, undefined);

    // Listed contextual findings never count toward the exit code.
    const contextualReport = spawnSync(process.execPath, [...args, '--include-contextual'], { encoding: 'utf8' });
    assert.equal(contextualReport.status, 0, contextualReport.stderr);
    const { findings } = JSON.parse(contextualReport.stdout);
    assert.deepEqual(
      findings.map((finding: { ruleId: string }) => finding.ruleId),
      ['go-http-call-without-deadline', 'python-requests-without-timeout'],
    );
    assert.ok(findings.every((finding: { contextualReason?: string }) => Boolean(finding.contextualReason)));
  },
);

test('request timeout advisories ignore locally shadowed import bindings', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'module-shadowed.py': `import requests
requests = {"cached": "value"}
requests.get("cached")
`,
    'module-import.py': `import requests
requests.get("https://example.test/")
`,
    'shadowed.py': `import requests as req

def annotated(req: object, url: str):
    return req.get(url)

def defaulted(url: str, req=default_client):
    return req.get(url)
`,
    'shadowed.go': `package example
import outbound "net/http"
func handler(w outbound.ResponseWriter, r *outbound.Request) {
    var outbound interface { Get(string) }
    outbound.Get("https://example.test/")
}
func parameterHandler(r *outbound.Request, outbound interface { Get(string) }) {
    outbound.Get("https://example.test/")
}
func rangeHandler(r *outbound.Request, clients []interface { Get(string) }) {
    for _, outbound := range clients {
        outbound.Get("https://example.test/")
    }
}
func ifHandler(r *outbound.Request, client interface { Get(string) }) {
    if outbound := client; outbound != nil {
        outbound.Get("cached")
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), ['module-import.py:2:python-requests-without-timeout']);
});

test('Go request advisories follow result and for-clause bindings', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'handler.go': `package example
import outbound "net/http"
type cache struct{}
func (cache) Get(string) bool { return true }
func resultHandler(r *outbound.Request) (outbound cache) {
    outbound.Get("cached")
    return
}
func loopHandler(r *outbound.Request, client *cache) {
    for outbound := client; outbound != nil && outbound.Get("cached"); {
        outbound.Get("cached")
        break
    }
    outbound.Get("https://example.test/")
}
func initializerHandler(r *outbound.Request) {
    for outbound, err := outbound.Get("https://example.test/"); err == nil; _ = outbound {
        break
    }
}
func postHandler(r *outbound.Request, client *cache) {
    for outbound := client; outbound != nil; outbound.Get("cached") {
        break
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'handler.go:14:go-http-call-without-deadline',
    'handler.go:17:go-http-call-without-deadline',
  ]);
});

test('Python request advisories follow class and loop-local bindings', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'class.py': `import requests

class Cache:
    requests = {}
    cached = requests.get("cached")

    def refresh(self, url):
        return requests.get(url)

class Remote:
    fetched = requests.get("https://example.test/")
`,
    'function-loop.py': `import requests as req
def lookup(caches):
    for _, req in caches:
        req.get("cached")

def remote(url):
    def local_lookup(caches):
        for req in caches:
            req.get("cached")
    return req.get(url)
`,
    'module-loop.py': `import requests as req
caches = []
for req in caches:
    req.get("cached")
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'class.py:8:python-requests-without-timeout',
    'class.py:11:python-requests-without-timeout',
    'function-loop.py:10:python-requests-without-timeout',
  ]);
});

test('Go request advisories preserve package resolution around switch initializers', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'switch.go': `package example
import outbound "net/http"
type cache struct{}
func (cache) Get(string) bool { return true }
func lookup(r *outbound.Request, cached cache) {
    switch outbound := cached; outbound.Get("current") {
    case outbound.Get("expired"):
        outbound.Get("cached")
    default:
        outbound.Get("default")
    }
    outbound.Get("https://example.test/")
}
func initializer(r *outbound.Request) {
    switch outbound, err := outbound.Get("https://example.test/"); err == nil {
    default:
        _ = outbound
    }
}
func typed(r *outbound.Request, cached cache, item any) {
    switch outbound := cached; item.(type) {
    case bool:
        outbound.Get("cached")
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'switch.go:12:go-http-call-without-deadline',
    'switch.go:15:go-http-call-without-deadline',
  ]);
});

test('Go request advisories treat type-switch aliases as case-local', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'type-switch.go': `package example
import outbound "net/http"
type cache struct{}
func (cache) Get(string) bool { return true }
func itemFrom(*outbound.Response, error) interface { Get(string) bool } { return cache{} }
func lookup(r *outbound.Request) {
    switch outbound := itemFrom(outbound.Get("https://example.test/")).(type) {
    case cache:
        outbound.Get("cached")
    default:
        outbound.Get("default")
    }
    outbound.Get("https://example.test/")
}
func unshadowed(r *outbound.Request, item any) {
    switch cached := item.(type) {
    case cache:
        _ = cached
        outbound.Get("https://example.test/")
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'type-switch.go:7:go-http-call-without-deadline',
    'type-switch.go:13:go-http-call-without-deadline',
    'type-switch.go:19:go-http-call-without-deadline',
  ]);
});

test(
  'Python request advisories distinguish unpacked bindings and lambda parameter names',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'bindings.py': `import requests

def local_lookup():
    requests, unused = ({}, None)
    return requests.get("cached")

def remote_lookup(url, handlers):
    handlers[requests], unused = ({}, None)
    return requests.get(url)

local = lambda requests: requests.get("cached")
local_default = lambda requests={}: requests.get("cached")
local_keywords = lambda **requests: requests.get("cached")
remote = lambda url: requests.get(url)
remote_default = lambda url=requests: requests.get(url)
default_value = lambda requests=requests.get("https://example.test/"): (
    requests.get("cached")
)
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'bindings.py:9:python-requests-without-timeout',
      'bindings.py:14:python-requests-without-timeout',
      'bindings.py:15:python-requests-without-timeout',
      'bindings.py:16:python-requests-without-timeout',
    ]);
  },
);

test('request advisories are disabled in the native scanner until enabled', nativeOnly, async (context) => {
  const requestsPerLine = 24;
  const pythonRule = 'python-requests-without-timeout';
  const goRule = 'go-http-call-without-deadline';
  const directory = fixture(context, {
    'outbound.py': `import requests\n${'requests.get(url); '.repeat(requestsPerLine)}\n`,
    'suppressed.py': 'import requests\nrequests.get(url)\n',
    'disabled.py': 'import requests\nrequests.get(url)\n',
    'policy.json': JSON.stringify({
      ignore: ['suppressed.py'],
      overrides: [{ files: ['disabled.py'], rules: { [pythonRule]: 'off' } }],
    }),
  });
  const file = path.join(directory, 'outbound.py');
  const policy = path.join(directory, 'policy.json');
  const output = context.mock.method(console, 'log', () => {});
  const reads = context.mock.method(fs, 'readFileSync');
  const spawn = context.mock.method(childProcess, 'spawn');
  syncBuiltinESMExports();
  context.after(() => {
    context.mock.restoreAll();
    syncBuiltinESMExports();
  });
  // A directory with exclusions and an explicit file can run in separate native batches.
  function assertNativeOffFlags(expected: string[]): void {
    assert.ok(spawn.mock.callCount() > 0);
    for (const call of spawn.mock.calls) {
      assert.deepEqual(
        call.arguments[1]?.filter((argument) => argument.startsWith('--off=')),
        expected,
      );
    }
    spawn.mock.resetCalls();
  }
  const args = [directory, file, '--json', '--loadwise-config', policy];

  assert.equal(await runPolyglot(args, 'reliability'), 0);
  const summary = JSON.parse(String(output.mock.calls[0]?.arguments[0]));
  assert.deepEqual(summary.findings, []);
  assert.equal(summary.scannedFiles, 2);
  assert.equal(summary.skippedFiles, 0);
  assert.equal(summary.contextualFindingCount, undefined);
  assertNativeOffFlags([`--off=${goRule}`, `--off=${pythonRule}`]);
  assert.ok(!reads.mock.calls.some(({ arguments: [filename] }) => filename === file));

  // Listed contextual findings never count toward the exit code.
  assert.equal(await runPolyglot([...args, '--include-contextual'], 'reliability'), 0);
  const report = JSON.parse(String(output.mock.calls[1]?.arguments[0]));
  assert.equal(report.scannedFiles, 2);
  assert.equal(report.skippedFiles, 0);
  assert.equal(report.contextualFindingCount, requestsPerLine);
  assert.equal(report.findings.length, requestsPerLine);
  assert.ok(report.findings.every((finding: { file: string }) => path.basename(finding.file) === 'outbound.py'));
  assert.equal(new Set(report.findings.map(({ id }: { id: string }) => id)).size, requestsPerLine);
  assertNativeOffFlags([]);

  fs.writeFileSync(policy, JSON.stringify({ rules: { [pythonRule]: 'off' } }));
  assert.equal(await runPolyglot([...args, '--include-contextual'], 'reliability'), 0);
  const disabled = JSON.parse(String(output.mock.calls[2]?.arguments[0]));
  assert.equal(disabled.scannedFiles, 3);
  assert.equal(disabled.skippedFiles, 0);
  assert.equal(disabled.contextualFindingCount, undefined);
  assert.deepEqual(disabled.findings, []);
  assertNativeOffFlags([`--off=${pythonRule}`]);

  fs.writeFileSync(
    policy,
    JSON.stringify({
      rules: { [pythonRule]: 'off' },
      overrides: [{ files: ['outbound.py'], rules: { [pythonRule]: 'warn' } }],
    }),
  );
  assert.equal(await runPolyglot([...args, '--include-contextual'], 'reliability'), 0);
  const enabledByOverride = JSON.parse(String(output.mock.calls[3]?.arguments[0]));
  assert.equal(enabledByOverride.scannedFiles, 3);
  assert.equal(enabledByOverride.skippedFiles, 0);
  assert.equal(enabledByOverride.contextualFindingCount, requestsPerLine);
  assert.equal(enabledByOverride.findings.length, requestsPerLine);
  assert.ok(
    enabledByOverride.findings.every((finding: { file: string }) => path.basename(finding.file) === 'outbound.py'),
  );
  assert.ok(enabledByOverride.findings.every((finding: { level: string }) => finding.level === 'warn'));
  assertNativeOffFlags([]);
});

test(
  'Java resource constructors accept exact JDK qualification and keep ownership controls',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Streams.java': `class Streams {
    void load(String path) throws Exception {
        var input = new java.io.FileInputStream(path);
        var connection = java.sql.DriverManager.getConnection(url);
        var custom = new vendor.FileInputStream(path);
        try (var reader = new java.io.FileReader(path)) { inspect(reader); }
        var writer = new java.io.FileWriter(path);
        try { inspect(writer); } finally { writer.close(); }
    }
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'Streams.java:3:java-resource-without-try',
      'Streams.java:4:java-resource-without-try',
    ]);
  },
);

test('Java rule flags resources outside try-with-resources only', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Reader.java': `import java.io.*;
import java.sql.*;

class Reader {
  void leaks(String path, javax.sql.DataSource dataSource) throws Exception {
    BufferedReader reader = new BufferedReader(new FileReader(path));
    Connection connection = DriverManager.getConnection("jdbc:x");
    Connection pooled = dataSource.getConnection();
    try (BufferedReader safe = new BufferedReader(new FileReader(path))) {
      safe.readLine();
    }
    FileInputStream manual = new FileInputStream(path);
    try {
      manual.read();
    } finally {
      manual.close();
    }
    StringBuilder builder = new StringBuilder();
  }
}
`,
    'src/test/java/ReaderTest.java': `import java.io.*;

class ReaderTest {
  void check() throws Exception {
    FileReader reader = new FileReader("x");
  }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Reader.java:6:java-resource-without-try',
    'Reader.java:7:java-resource-without-try',
    'Reader.java:8:java-resource-without-try',
  ]);
  assert.deepEqual((await checkPolyglot([directory])).findings, []);
});

test('Java monitor coverage stops at a deferred formatter callback', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Deferred.java': `import java.text.SimpleDateFormat;
class Deferred {
  static final SimpleDateFormat FORMAT = new SimpleDateFormat("yyyy");
  static synchronized Runnable later() {
    return () -> FORMAT.format(new java.util.Date());
  }
  static Runnable worker() {
    synchronized (FORMAT) {
      return new Runnable() {
        public void run() { FORMAT.format(new java.util.Date()); }
      };
    }
  }
  static Runnable guarded() {
    return () -> { synchronized (FORMAT) { FORMAT.format(new java.util.Date()); } };
  }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Deferred.java:5:java-shared-date-format',
    'Deferred.java:10:java-shared-date-format',
  ]);
});

test('Java reports an unsynchronized static SimpleDateFormat use only', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Dates.java': `import java.text.SimpleDateFormat;
import java.time.format.DateTimeFormatter;
import java.util.Date;
class Dates {
  static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy-MM-dd");
  static final ThreadLocal<SimpleDateFormat> ISOLATED = ThreadLocal.withInitial(() -> new SimpleDateFormat("yyyy"));
  static final DateTimeFormatter IMMUTABLE = DateTimeFormatter.ISO_LOCAL_DATE;
  String unsafe(Date value) { return SHARED.format(value); }
  static synchronized String methodLock(Date value) { return SHARED.format(value); }
  String blockLock(Date value) { synchronized (SHARED) { return SHARED.format(value); } }
  String classLock(Date value) { synchronized (Dates.class) { return SHARED.format(value); } }
  synchronized String instanceMethod(Date value) { return SHARED.format(value); }
  String instanceBlock(Date value) { synchronized (this) { return SHARED.format(value); } }
  String unrelatedBlock(Date value) { synchronized (value) { return SHARED.format(value); } }
  static SimpleDateFormat MUTABLE = new SimpleDateFormat("yyyy");
  String mutable(Date value) { return MUTABLE.format(value); }
  String local(Date value) { return new SimpleDateFormat("yyyy").format(value); }
  String threadLocal(Date value) { return ISOLATED.get().format(value); }
  String shadowed(SimpleDateFormat SHARED, Date value) { return SHARED.format(value); }
  void later(Date value) { SHARED.format(value); SimpleDateFormat SHARED = new SimpleDateFormat(); SHARED.format(value); }
  void adjacent(Date value) { if (ready) { SimpleDateFormat SHARED = new SimpleDateFormat(); } SHARED.format(value); }
}`,
  });
  const findings = (await reliabilityIds(directory)).filter((item) => item.endsWith(':java-shared-date-format'));
  assert.deepEqual(findings, [
    'Dates.java:8:java-shared-date-format',
    'Dates.java:12:java-shared-date-format',
    'Dates.java:13:java-shared-date-format',
    'Dates.java:14:java-shared-date-format',
    'Dates.java:16:java-shared-date-format',
    'Dates.java:20:java-shared-date-format',
    'Dates.java:21:java-shared-date-format',
  ]);
});

test('Java recognizes a dedicated date formatter lock only if it protects every use', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'AliasDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class AliasDates {
  static final SimpleDateFormat EXPOSED = new SimpleDateFormat("yyyy");
  private static final Object LOCK = new Object();
  private static final SimpleDateFormat SHARED = EXPOSED;
  String render(Date date) { synchronized (LOCK) { return SHARED.format(date); } }
}`,
    'DedicatedDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class DedicatedDates {
  @Deprecated private static final Object LOCK = new Object();
  @Deprecated private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
  static final String LABEL = SHARED.format(new Date(0));
  String render(Date date) { synchronized (LOCK) { return SHARED.format(date); } }
  java.util.Date parse(String text) throws Exception {
    synchronized (LOCK) { return SHARED.parse(text); }
  }
}`,
    'DeferredDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class DeferredDates {
  private static final Object LOCK = new Object();
  private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
  @Deprecated static final java.util.function.Supplier<String> LATER = () -> SHARED.format(new Date(0));
  String render(Date date) { synchronized (LOCK) { return SHARED.format(date); } }
}`,
    'MixedDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class MixedDates {
  private static final Object LOCK = new Object();
  private static final Object OTHER = new Object();
  private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
  String render(Date date) { synchronized (LOCK) { return SHARED.format(date); } }
  String mixed(Date date) { synchronized (OTHER) { return SHARED.format(date); } }
  String unlocked(Date date) { return SHARED.format(date); }
}`,
    'NestedDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class NestedDates {
  static class Inner {
    private static final Object LOCK = new Object();
    private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
    String render(Date date) { synchronized (LOCK) { return SHARED.format(date); } }
  }
  String unlocked(Date date) { return Inner.SHARED.format(date); }
}`,
    'ShadowedLock.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class ShadowedLock {
  private static final Object LOCK = new Object();
  private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
  String render(Date date) { synchronized (LOCK) { return SHARED.format(date); } }
  String shadow(Object LOCK, Date date) { synchronized (LOCK) { return SHARED.format(date); } }
}`,
  });
  const findings = (await reliabilityIds(directory)).filter((item) => item.endsWith(':java-shared-date-format'));
  assert.deepEqual(findings, [
    'AliasDates.java:7:java-shared-date-format',
    'DeferredDates.java:6:java-shared-date-format',
    'DeferredDates.java:7:java-shared-date-format',
    'MixedDates.java:7:java-shared-date-format',
    'MixedDates.java:8:java-shared-date-format',
    'MixedDates.java:9:java-shared-date-format',
    'NestedDates.java:7:java-shared-date-format',
    'ShadowedLock.java:6:java-shared-date-format',
    'ShadowedLock.java:7:java-shared-date-format',
  ]);
});

test('Java distinguishes direct date formatter initialization from deferred execution', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'InitialDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class InitialDates {
  private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
  @Deprecated static final String LABEL = SHARED.format(new Date(0));
  static final String BLOCK_LABEL;
  static { BLOCK_LABEL = SHARED.format(new Date(0)); }
  @Deprecated static final java.util.function.Supplier<String> LATER = () -> SHARED.format(new Date(0));
  static final java.util.function.Supplier<String> LATER_ANONYMOUS = new java.util.function.Supplier<String>() {
    public String get() { return SHARED.format(new Date(0)); }
  };
  @Label("static") final String instanceLabel = SHARED.format(new Date(0));
  @interface Label { String value(); }
}`,
  });
  const findings = (await reliabilityIds(directory)).filter((item) => item.endsWith(':java-shared-date-format'));
  assert.deepEqual(findings, [
    'InitialDates.java:8:java-shared-date-format',
    'InitialDates.java:10:java-shared-date-format',
    'InitialDates.java:12:java-shared-date-format',
  ]);
});

test('Java distinguishes constructor and initializer locals from the static formatter', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'ConstructedDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class ConstructedDates {
  private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
  {
    SHARED.format(new Date(0));
    {
      SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
      SHARED.format(new Date(0));
    }
  }
  ConstructedDates() {
    SHARED.format(new Date(0));
    SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
    SHARED.format(new Date(0));
  }
  ConstructedDates(SimpleDateFormat SHARED) {
    SHARED.format(new Date(0));
  }
  ConstructedDates(Date date) {
    if (date == null) {
      SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
      SHARED.format(date);
    }
    SHARED.format(date);
  }
}`,
  });
  assert.deepEqual(
    (await reliabilityIds(directory)).filter((item) => item.endsWith(':java-shared-date-format')),
    [
      'ConstructedDates.java:6:java-shared-date-format',
      'ConstructedDates.java:13:java-shared-date-format',
      'ConstructedDates.java:25:java-shared-date-format',
    ],
  );
});

test('Java date formatter loop shadowing is limited to the enhanced-for body', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'LoopDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
class LoopDates {
  private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
  void render(Date date) {
    for (SimpleDateFormat SHARED : fixtures(SHARED.format(date))) {
      if (date != null) SHARED.format(date);
    }
    SHARED.format(date);
  }
  java.util.List<SimpleDateFormat> fixtures(String value) { return java.util.List.of(new SimpleDateFormat("yyyy")); }
}`,
  });
  const findings = (await reliabilityIds(directory)).filter((item) => item.endsWith(':java-shared-date-format'));
  assert.deepEqual(findings, ['LoopDates.java:6:java-shared-date-format', 'LoopDates.java:9:java-shared-date-format']);
});

test('Java date formatter lambda parameters shadow only their own bodies', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'LambdaDates.java': `import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.function.Function;
import java.util.function.Supplier;
class LambdaDates {
  private static final SimpleDateFormat SHARED = new SimpleDateFormat("yyyy");
  Function<SimpleDateFormat, String> typed = (SimpleDateFormat SHARED) -> SHARED.format(new Date(0));
  Function<SimpleDateFormat, String> inferred = SHARED -> SHARED.format(new Date(0));
  Function<SimpleDateFormat, String> parenthesized = (SHARED) -> SHARED.format(new Date(0));
  Function<SimpleDateFormat, Supplier<String>> nested = SHARED -> () -> SHARED.format(new Date(0));
  Supplier<String> captured = () -> SHARED.format(new Date(0));
  Function<Date, String> another = date -> SHARED.format(date);
  String outside(Date date) { return SHARED.format(date); }
}`,
  });
  const findings = (await reliabilityIds(directory)).filter((item) => item.endsWith(':java-shared-date-format'));
  assert.deepEqual(findings, [
    'LambdaDates.java:11:java-shared-date-format',
    'LambdaDates.java:12:java-shared-date-format',
    'LambdaDates.java:13:java-shared-date-format',
  ]);
});

test('C# finally and using blocks distinguish disposal from inspecting an open stream', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'FileLoader.cs': `using System.IO;
class FileLoader {
    async Task Load(string path) {
        var open = new StreamReader(path);
        try { Inspect(open); } finally { Log(open.EndOfStream); }
        var closed = new StreamReader(path);
        try { Inspect(closed); } finally { closed.Close(); }
        var disposed = new StreamReader(path);
        try { Inspect(disposed); } finally { disposed?.Dispose(); }
        var writer = new StreamWriter(path);
        try { Write(writer); } finally { await writer.DisposeAsync(); }
        var another = new StreamReader(path);
        try { Inspect(another); } finally { Close(another); }
        var inspected = new StreamReader(path);
        using (var operation = Begin()) { Inspect(inspected); }
        var alias = new StreamReader(path);
        using (var owner = alias) { Inspect(owner); }
        var lazy = new StreamReader(path);
        try { Inspect(lazy); } finally { Action release = () => lazy.Dispose(); }
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'FileLoader.cs:4:csharp-disposable-without-using',
    'FileLoader.cs:14:csharp-disposable-without-using',
    'FileLoader.cs:18:csharp-disposable-without-using',
  ]);
});

test('C# completion guards stop applying after the Task changes', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Check.cs': `using System.Threading.Tasks;
class Check {
    async Task<int> Read(Task<int> task, Task<int> next) {
        if (task.IsCompleted) {
            var original = task.Result;
            task = next;
            return task.Result;
        }
        if (next.IsCompletedSuccessfully) {
            Reset(ref next);
            return next.GetAwaiter().GetResult();
        }
        return await task;
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Check.cs:7:csharp-sync-task-wait-in-async',
    'Check.cs:11:csharp-sync-task-wait-in-async',
  ]);
});

test('C# rule flags undisposed streams and connections but not using or HttpClient', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Store.cs': `using System.IO;
using System.Net.Http;
using Microsoft.Data.SqlClient;

class Store {
  void Run(string path) {
    var stream = new FileStream(path, FileMode.Open);
    var connection = new SqlConnection("x");
    using var safe = new StreamReader(path);
    using (var scoped = new StreamWriter(path)) { scoped.Write("x"); }
    var client = new HttpClient();
    var builder = new System.Text.StringBuilder();
  }
}
`,
    'StoreTests.cs': `using System.IO;

class StoreTests {
  void Check() {
    var stream = new FileStream("x", FileMode.Open);
  }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Store.cs:7:csharp-disposable-without-using',
    'Store.cs:8:csharp-disposable-without-using',
  ]);
  assert.deepEqual((await checkPolyglot([directory])).findings, []);
});

test('Rust direct blocking std calls are reported on the async execution path', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'worker.rs': `async fn load(path: &str, delay: std::time::Duration) {
    std::thread::sleep(delay);
    let _ = std::fs::read(path);
    let work = move || std::fs::read(path);
    let _ = tokio::task::spawn_blocking(move || std::thread::sleep(delay)).await;
    let _ = tokio::fs::read(path).await;
}
fn run_sync(delay: std::time::Duration) {
    std::thread::sleep(delay);
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'worker.rs:2:rust-blocking-std-in-async',
    'worker.rs:3:rust-blocking-std-in-async',
  ]);
});

test(
  'Rust blocking calls distinguish deferred async blocks from inline polls and executor spawns',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'async-blocks.rs': `async fn do_work(path: &str) {
    let _future = async { std::fs::read(path) };
    let _future = async { async { std::fs::read(path) }.await };
    let _ = async { std::fs::read(path) }.await;
    let _ = (async move { std::fs::read(path) }).await;
    let _ = tokio::spawn(async move { std::fs::read(path) }).await;
    let _ = tokio::task::spawn(async move { std::fs::read(path) });
    let _ = unknown_executor(async move { std::fs::read(path) });
    let _ = async { let _future = async { std::fs::read(path) }; }.await;
    let _ = tokio::task::spawn_blocking(move || async { std::fs::read(path) });
    let _ = async { async { std::fs::read(path) }.await }.await;
    let future = async { std::fs::read(path) };
    let _ = future.await;
    let scheduled = async { std::fs::read(path) };
    let _ = tokio::spawn(scheduled);
    let not_used = async { std::fs::read(path) };
    let not_used = async { () };
    not_used.await;
    let delayed = async { std::fs::read(path) };
    setup();
    delayed.await;
    let scheduled_later = async { std::fs::read(path) };
    setup();
    tokio::spawn(scheduled_later);
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'async-blocks.rs:4:rust-blocking-std-in-async',
      'async-blocks.rs:5:rust-blocking-std-in-async',
      'async-blocks.rs:6:rust-blocking-std-in-async',
      'async-blocks.rs:7:rust-blocking-std-in-async',
      'async-blocks.rs:11:rust-blocking-std-in-async',
      'async-blocks.rs:12:rust-blocking-std-in-async',
      'async-blocks.rs:14:rust-blocking-std-in-async',
      'async-blocks.rs:19:rust-blocking-std-in-async',
      'async-blocks.rs:22:rust-blocking-std-in-async',
    ]);
  },
);

test(
  'Go database and HTTP rules check method and closure parameters in their own scope',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'cases.go': `package demo
import "database/sql"
import "net/http"
func (store Store) exists(db *sql.DB) (bool, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return false, err }
  for rows.Next() { return true, nil }
  return false, rows.Err()
}
var countRows = func(db *sql.DB) (int, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return 0, err }
  defer rows.Close()
  count := 0
  for rows.Next() { count++ }
  return count, nil
}
func (service Service) handle(request *http.Request) {
  http.Get(url)
  func() { http.Get(url) }()
}
var handler = func(request *http.Request) { http.Get(url) }
func (http Service) shadowed(request *http.Request) { http.Get(url) }
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'cases.go:5:go-sql-rows-leaked',
      'cases.go:11:go-sql-rows-unchecked-err',
      'cases.go:19:go-http-call-without-deadline',
      'cases.go:22:go-http-call-without-deadline',
    ]);
  },
);

test('Rust reports a proven standard MutexGuard spanning a later await', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'lock.rs': `async fn held(lock: &std::sync::Mutex<i32>) {
    let guard: std::sync::MutexGuard<'_, i32> = lock.lock().unwrap();
    refresh().await;
    use_value(*guard);
}
async fn dropped(lock: &std::sync::Mutex<i32>) {
    let guard: std::sync::MutexGuard<'_, i32> = lock.lock().unwrap();
    drop(guard);
    refresh().await;
}
async fn scoped(lock: &std::sync::Mutex<i32>) {
    {
        let guard: std::sync::MutexGuard<'_, i32> = lock.lock().unwrap();
        use_value(*guard);
    }
    refresh().await;
}
async fn async_lock(lock: &tokio::sync::Mutex<i32>) {
    let guard: tokio::sync::MutexGuard<'_, i32> = lock.lock().await;
    refresh().await;
    use_value(*guard);
}
async fn inferred(lock: &std::sync::Mutex<i32>) {
    let guard = lock.lock().unwrap();
    let result = refresh().await;
    use_value(*guard);
}
async fn released(lock: &std::sync::Mutex<i32>) {
    let guard = lock.lock().unwrap();
    drop(guard);
    let result = refresh().await;
}
async fn other(lock: &AnotherLock) {
    let guard = lock.lock().unwrap();
    let result = refresh().await;
}
async fn returning(lock: &std::sync::Mutex<i32>) {
    let guard: std::sync::MutexGuard<'_, i32> = lock.lock().unwrap();
    return refresh().await;
}
use std::sync::Mutex;
async fn imported(lock: &Mutex<i32>) {
    let guard = lock.lock().expect("poisoned");
    refresh().await
}
async fn deferred(lock: &Mutex<i32>) {
    let guard = lock.lock().unwrap();
    let later = async { refresh().await };
}
async fn shadowed(lock: &Mutex<i32>) {
    let lock = AnotherLock::new();
    let guard = lock.lock().unwrap();
    refresh().await;
}
async fn borrowed(lock: &Mutex<i32>) {
    let guard = lock.lock().unwrap();
    work(&guard);
    refresh().await;
}
async fn moved(lock: &Mutex<i32>) {
    let guard = lock.lock().unwrap();
    take(guard);
    refresh().await;
}
async fn discarded(lock: &Mutex<i32>) {
    let guard = lock.lock().unwrap();
    work(&guard);
    std::mem::drop(guard);
    refresh().await;
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'lock.rs:2:rust-mutex-guard-across-await',
    'lock.rs:24:rust-mutex-guard-across-await',
    'lock.rs:38:rust-mutex-guard-across-await',
    'lock.rs:43:rust-mutex-guard-across-await',
    'lock.rs:56:rust-mutex-guard-across-await',
  ]);
});

test('Rust rule flags unwrap in production code only', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'lib.rs': `use std::sync::Mutex;

static NAME: std::sync::LazyLock<String> = std::sync::LazyLock::new(|| "a".parse().unwrap());

pub fn parse(input: &str, lock: &Mutex<i32>) -> i32 {
    let guard = lock.lock().unwrap();
    let value = input.parse::<i32>().unwrap();
    let safe = input.parse::<i32>().unwrap_or(0);
    value + safe + *guard
}

#[test]
fn single_test() {
    "1".parse::<i32>().unwrap();
}

#[cfg(test)]
mod tests {
    #[test]
    fn nested() {
        "1".parse::<i32>().unwrap();
    }
}
`,
    'tests/integration.rs': `fn check() {
    "1".parse::<i32>().unwrap();
}
`,
    'build.rs': `fn main() {
    "1".parse::<i32>().unwrap();
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), ['lib.rs:7:rust-unwrap-in-production']);
  assert.deepEqual((await checkPolyglot([directory])).findings, []);
});

test('regression: C# async void with modifiers, handler shapes and ownership transfer', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Handlers.cs': `class Handlers {
  public async void Foo() {}
  protected override async void Bar() {}
  async void Ok(object sender, EventArgs e) {}
  async void Click(Button sender, RoutedEventArgs e) {}
  async void Two(int a, int b) {}
  async Task Fine() {}
  void Owned() {
    var stream = new FileStream("a", FileMode.Open);
    using var reader = new StreamReader(stream);
    var guarded = new FileStream("b", FileMode.Open);
    try { guarded.Read(); } finally { guarded.Dispose(); }
    var returned = new FileStream("c", FileMode.Open);
    var scoped = new FileStream("d", FileMode.Open);
    using (scoped) { scoped.Read(); }
    return returned;
  }
  void Leaks() {
    var leak = new FileStream("x", FileMode.Open);
    leak.Read();
  }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Handlers.cs:2:csharp-async-void',
    'Handlers.cs:6:csharp-async-void',
    'Handlers.cs:19:csharp-disposable-without-using',
  ]);
});

test('regression: Go non-error results and deliberate Close discard', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'main.go': `package demo

func run() {
	dir, _ := filepath.Split(path)
	char, _ := utf8.DecodeRuneInString(text)
	caller, _, _, _ := runtime.Caller(0)
	index, _ := slices.BinarySearch(items, 1)
	user, _ := request.BasicAuth()
	_ = file.Close()
	_ = file.Sync()
	value, _ := cache.Get("k")
	item, _ := queue.Pop()
	body, _ := json.Marshal(item)
	found, _ := lru.Get(1)
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), ['main.go:10:go-error-discarded', 'main.go:13:go-error-discarded']);
});

test('Go triple returns only exempt known singleflight shared flags', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'group.go': `package demo
import "golang.org/x/sync/singleflight"
func run(group *singleflight.Group, custom *Custom) {
  value, err, _ := group.Do(key, load)
  value, err, _ = group.Do(key, load)
  value, err, _ = custom.Do(key, load)
  count, readErr, _ := custom.Read(buf)
  func(group *Custom) {
    result, err, _ := group.Do(key, load)
  }(custom)
  value, _, _ = group.Do(key, load)
}
`,
  });
  assert.deepEqual(
    await reliabilityIds(directory),
    [6, 7, 9, 11].map((line) => `group.go:${line}:go-error-discarded`),
  );
});

test(
  'regression: Go pem.Decode rest, singleflight shared flag and logger.Sync discards',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'main.go': `package demo
import ("encoding/pem"; "golang.org/x/sync/singleflight"; "go.uber.org/zap")
func run(data []byte, group *singleflight.Group, logger *zap.Logger, catalog *Catalog, text string) {
	block, _ := pem.Decode(data)
	value, err, _ := group.Do(key, load)
	_ = logger.Sync()
	_ = catalog.Sync()
	number, _ := strconv.Atoi(text)
	err, _ := strconv.Atoi(text)
}
func flush(logger *Catalog) {
	_ = logger.Sync()
}
func nested(logger *zap.Logger, file *os.File) {
	func(logger *os.File) {
		_ = logger.Sync()
	}(file)
	func() (logger *os.File) {
		logger = file
		_ = logger.Sync()
		return
	}()
	func() { _ = logger.Sync() }()
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'main.go:7:go-error-discarded',
      'main.go:8:go-error-discarded',
      'main.go:9:go-error-discarded',
      'main.go:12:go-error-discarded',
      'main.go:16:go-error-discarded',
      'main.go:20:go-error-discarded',
    ]);
  },
);

test(
  'Go shared flag and logger exceptions require the library import and a visible parameter',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'custom.go': `package demo
import ("example.com/singleflight"; "example.com/zap")
func run(group *singleflight.Group, logger *zap.Logger) {
  value, err, _ := group.Do(key, load)
  _ = logger.Sync()
}
`,
      'real.go': `package demo
import ("golang.org/x/sync/singleflight"; "go.uber.org/zap")
var group, logger = custom, custom
func run(group *singleflight.Group, logger *zap.Logger, custom *Custom) {
  var nested = func() {
    var group = custom
    var logger = custom
    value, err, _ := group.Do(key, load)
    _ = logger.Sync()
  }
  value, err, _ := group.Do(key, load)
  _ = logger.Sync()
  {
    value, err, _ = group.Do(key, load)
    _ = logger.Sync()
    group := custom
    var (logger = custom;)
    value, err, _ = group.Do(key, load)
    _ = logger.Sync()
  }
  value, err, _ = group.Do(key, load)
  _ = logger.Sync()
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'custom.go:4:go-error-discarded',
      'custom.go:5:go-error-discarded',
      ...[8, 9, 18, 19].map((line) => `real.go:${line}:go-error-discarded`),
    ]);
  },
);

test('Go discard exceptions resolve explicit package aliases and reject lookalikes', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'aliases.go': `package demo
import (
  sf "golang.org/x/sync/singleflight"
  log "go.uber.org/zap"
  blocks "encoding/pem"
  pem "example.com/decoder"
  zap "example.com/logger"
  singleflight "example.com/request"
)
func run(group *sf.Group, logger *log.SugaredLogger, other *singleflight.Group, custom *zap.Logger) {
  value, err, _ := group.Do(key, load)
  _ = logger.Sync()
  block, _ := blocks.Decode(data)
  mock, _ := pem.Decode(data)
  _ = custom.Sync()
  value, err, _ = other.Do(key, load)
  { blocks := decoder; value, _ = blocks.Decode(data) }
}
func shadow(blocks *Custom) { value, _ := blocks.Decode(data) }
`,
  });
  assert.deepEqual(
    await reliabilityIds(directory),
    [14, 15, 16, 17, 19].map((line) => `aliases.go:${line}:go-error-discarded`),
  );
});

test('Go short declarations reuse parameters only in the immediate function body', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'scopes.go': `package demo
import ("golang.org/x/sync/singleflight"; "go.uber.org/zap"; "encoding/pem")
func run(group *singleflight.Group, logger *zap.Logger) {
  group, ok := lookup()
  found, logger := getLogger()
  value, err, _ := group.Do(key, load)
  _ = logger.Sync()
  func() { _ = logger.Sync() }()
  {
    group, ok := custom()
    value, err, _ = group.Do(key, load)
  }
  func() {
    logger, ok := custom()
    _ = logger.Sync()
  }()
  if group, ok := custom(); ok { value, err, _ = group.Do(key, load) }
  pem, valid := decoder()
  block, _ := pem.Decode(data)
}
func (worker *Worker) reload(group *singleflight.Group) {
  group, ok := lookup()
  value, err, _ := group.Do(key, load)
  func(logger *zap.Logger) {
    logger, ok := getLogger()
    _ = logger.Sync()
  }(worker.logger)
}
`,
  });
  assert.deepEqual(
    await reliabilityIds(directory),
    [11, 15, 17, 19].map((line) => `scopes.go:${line}:go-error-discarded`),
  );
});

test('Go single-result error discards use standard package and SQL receiver evidence', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'store.go': `package example
import ("database/sql"; "encoding/json"; "os")
func run(rows *sql.Rows, data []byte, target any, path string, unrelated custom) error {
  _ = json.Unmarshal(data, target)
  _ = rows.Scan(target)
  _ = os.WriteFile(path, data, 0644)
  _ = unrelated.Unmarshal(data, target)
  _ = unrelated.Scan(target)
  _ = unrelated.WriteFile(path, data, 0644)
  if err := json.Unmarshal(data, target); err != nil { return err }
  { rows := unrelated; _ = rows.Scan(target) }
  return nil
}
func shadowed(json custom, data []byte, target any) { _ = json.Unmarshal(data, target) }
func grouped(other, json custom) { _ = json.Unmarshal(nil, nil) }
func declared(data []byte, target any) { var json custom; _ = json.Unmarshal(data, target) }
func outerScope(other custom) { json := other; { _ = json.Unmarshal(nil, nil) } }
func innerScope(rows *sql.Rows, other custom) {
  func(rows custom) { _ = rows.Scan() }(other)
}
func scanCaptured(rows *sql.Rows) {
  func() { _ = rows.Scan() }()
}
func (json custom) methodShadow() { _ = json.Unmarshal(nil, nil) }
func (worker custom) methodCall() { _ = json.Unmarshal(nil, nil) }
func namedResult() (json custom) { _ = json.Unmarshal(nil, nil); return }
func nestedResult(rows *sql.Rows) {
  func() (rows custom) { _ = rows.Scan(); return }()
}
`,
    'similar_names.go': `package example
import ("example.com/json"; "example.com/os"; "example.com/sql")
func run(rows *sql.Rows, data []byte, target any, path string) {
  _ = json.Unmarshal(data, target)
  _ = rows.Scan(target)
  _ = os.WriteFile(path, data, 0644)
}
`,
  });
  assert.deepEqual(
    await reliabilityIds(directory),
    [4, 5, 6, 22, 25].map((line) => `store.go:${line}:go-error-discarded`),
  );
});

test('regression: Java later try/finally, return and field assignment', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Owned.java': `import java.io.*;

class Owned {
  FileReader field;
  FileReader returned(String path) throws Exception {
    FileReader guarded = new FileReader(path);
    work();
    try { guarded.read(); } finally { guarded.close(); }
    FileReader result = new FileReader(path);
    return result;
  }
  void java9(javax.sql.DataSource ds) throws Exception {
    java.sql.Connection conn = DriverManager.getConnection("jdbc:x");
    try (conn) { conn.close(); }
  }
  void stored(String path) throws Exception {
    FileReader kept = new FileReader(path);
    this.field = kept;
    FileReader leaked = new FileReader(path);
    leaked.read();
  }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), ['Owned.java:19:java-resource-without-try']);
});

test(
  'regression: Java finally block requires disposal or ownership transfer rather than any mention',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'FinallyEvidence.java': `import java.sql.*;

class FinallyEvidence {
  void printOnly(String url) throws Exception {
    Connection conn = DriverManager.getConnection(url);
    try {
      conn.createStatement();
    } finally {
      System.out.println(conn);
    }
  }
  void closeOther(String url) throws Exception {
    Connection conn = DriverManager.getConnection(url);
    Connection other = DriverManager.getConnection(url);
    try {
      conn.createStatement();
    } finally {
      other.close();
    }
  }
  void closeSelf(String url) throws Exception {
    Connection conn = DriverManager.getConnection(url);
    try {
      conn.createStatement();
    } finally {
      conn.close();
    }
  }
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'FinallyEvidence.java:5:java-resource-without-try',
      'FinallyEvidence.java:13:java-resource-without-try',
    ]);
  },
);

test('regression: Python re-raising bare except and only broad swallowed catches', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'service.py': `def run():
    try:
        work()
    except:
        cleanup()
        raise
    try:
        work()
    except FileNotFoundError:
        pass
    try:
        work()
    except (ValueError, ImportError):
        pass
    try:
        work()
    except Exception:
        pass
    try:
        work()
    except (ValueError, BaseException):
        pass
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'service.py:17:python-swallowed-exception',
    'service.py:21:python-swallowed-exception',
  ]);
});

test(
  'Python and Go report a locally owned file or response returned as contents without cleanup',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'resource.py': `def leak(path):
    handle = open(path)
    return handle.read()

def context_managed(path):
    with open(path) as handle:
        return handle.read()

def transfer(path):
    handle = open(path)
    return handle

def shadowed(path, open):
    handle = open(path)
    return handle.read()
`,
      'resource.go': `package example
import ("io"; "net/http")
func leak(url string) ([]byte, error) {
    response, err := http.Get(url)
    if err != nil { return nil, err }
    return io.ReadAll(response.Body)
}
func closed(url string) ([]byte, error) {
    response, err := http.Get(url)
    if err != nil { return nil, err }
    defer response.Body.Close()
    return io.ReadAll(response.Body)
}
func transfer(url string) (io.ReadCloser, error) {
    response, err := http.Get(url)
    if err != nil { return nil, err }
    return response.Body, nil
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'resource.go:4:go-http-response-body-not-closed',
      'resource.py:2:python-file-not-closed',
    ]);
  },
);

test(
  'native resource ownership requires a built-in acquisition and an unhandled success path',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'controls.py': `def local_wrapper(contents):
    from io import StringIO as open
    handle = open(contents)
    return handle.read()

def closed(path):
    handle = open(path)
    contents = handle.read()
    handle.close()
    return contents

def attached(path, owner):
    handle = open(path)
    owner.handle = handle
    return handle.read()

def wrapper(path, read_and_close):
    handle = open(path)
    return read_and_close(handle)
`,
      'controls.go': `package example
import ("io"; "net/http")
func cleanupInSuccessBranch(url string) ([]byte, error) {
    response, err := http.Get(url)
    if err != nil { return nil, err } else { defer response.Body.Close() }
    return io.ReadAll(response.Body)
}
func attached(url string, owner *http.Response) ([]byte, error) {
    response, err := http.Get(url)
    if err != nil { return nil, err }
    owner.Body = response.Body
    return io.ReadAll(response.Body)
}
func shadowed(url string, client *http.Client) ([]byte, error) {
    var http = client
    response, err := http.Get(url)
    if err != nil { return nil, err }
    return io.ReadAll(response.Body)
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), []);
  },
);

test('resource ownership respects earlier cleanup and binding scope', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'deferred.go': `package example
import ("io"; "net/http")
func closed(url string) ([]byte, error) {
    var response *http.Response
    defer func() { if response != nil { response.Body.Close() } }()
    response, err := http.Get(url)
    if err != nil { return nil, err }
    return io.ReadAll(response.Body)
}
func nested(url string) ([]byte, error) {
    var response *http.Response
    defer func() { if response != nil { response.Body.Close() } }()
    {
        response, err := http.Get(url)
        if err != nil { return nil, err }
        return io.ReadAll(response.Body)
    }
}
type reader struct{}
func (reader) method(url string, io closer) ([]byte, error) {
    response, err := http.Get(url)
    if err != nil { return nil, err }
    return io.ReadAll(response.Body)
}
func literal() {
    _ = func(url string, http client) ([]byte, error) {
        response, err := http.Get(url)
        if err != nil { return nil, err }
        return io.ReadAll(response.Body)
    }
}
type closer struct{}
func (closer) ReadAll(body io.ReadCloser) ([]byte, error) {
    defer body.Close()
    return io.ReadAll(body)
}
type client interface { Get(string) (*http.Response, error) }
type closingBytes []byte
func (closingBytes) ReadAll(body io.ReadCloser) ([]byte, error) {
    defer body.Close()
    return io.ReadAll(body)
}
func namedResult(url string) (io closingBytes, err error) {
    response, err := http.Get(url)
    if err != nil { return nil, err }
    return io.ReadAll(response.Body)
}
func constShadow(url string) ([]byte, error) {
    const io closingBytes = nil
    response, err := http.Get(url)
    if err != nil { return nil, err }
    return io.ReadAll(response.Body)
}
`,
    'reachable.py': `cached = None
def global_handle(path):
    global cached
    cached = open(path)
    return cached.read()

def owner():
    cached = None
    def nonlocal_handle(path):
        nonlocal cached
        cached = open(path)
        return cached.read()
    return nonlocal_handle

def outer():
    global cached
    def local_handle(path):
        cached = open(path)
        return cached.read()
    return local_handle
`,
    'tuple_binding.py': `from io import StringIO
open, marker = StringIO, None
def read(contents):
    handle = open(contents)
    return handle.read()
`,
    'loop_binding.py': `def read(contents, choices):
    for (open, marker) in choices:
        pass
    handle = open(contents)
    return handle.read()
`,
    'with_binding.py': `def read(contents, factory):
    with factory() as open:
        pass
    handle = open(contents)
    return handle.read()
`,
    'walrus_binding.py': `def read(path, factory):
    (open := factory)
    handle = open(path)
    return handle.read()
`,
    'capture_binding.py': `def read(factory):
    match factory:
        case open:
            pass
    handle = open("unused")
    return handle.read()

def aliased(factory):
    match factory:
        case [_] as open:
            pass
    handle = open("unused")
    return handle.read()
`,
    'member_assignment.py': `def read(path, holder):
    holder.open, marker = None, None
    handle = open(path)
    return handle.read()
`,
  });
  const { findings } = await checkPolyglot([directory], 'reliability');
  const ids = findings.map((finding) => `${path.basename(finding.file)}:${finding.line}:${finding.ruleId}`);
  assert.deepEqual(ids, [
    'deferred.go:14:go-http-response-body-not-closed',
    'member_assignment.py:3:python-file-not-closed',
    'reachable.py:18:python-file-not-closed',
  ]);
  assert.ok(findings.every(({ fix }) => fix === undefined));
});

test('regression: Rust test attributes and test-only files', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'lib.rs': `fn prod() { "1".parse::<i32>().unwrap(); }
#[tokio::test(flavor = "multi_thread")]
async fn first() { "1".parse::<i32>().unwrap(); }
#[test_case(1)]
fn second(value: i32) { "1".parse::<i32>().unwrap(); }
#[rstest(value, case(1))]
fn third(value: i32) { "1".parse::<i32>().unwrap(); }
#[cfg(all(test, feature = "x"))]
mod checks { fn nested() { "1".parse::<i32>().unwrap(); } }
#[wasm_bindgen_test]
fn wasm() { "1".parse::<i32>().unwrap(); }
#[bench]
fn timing() { "1".parse::<i32>().unwrap(); }
#[quickcheck]
fn prop() { "1".parse::<i32>().unwrap(); }
#[cfg(test)]
impl Helper { fn build() { "1".parse::<i32>().unwrap(); } }
#[test]
/// A documented test
fn documented() { "1".parse::<i32>().unwrap(); }
#[cfg(test)]
/* A comment on this module */
mod fixtures { fn setup() { "1".parse::<i32>().unwrap(); } }
// This item has no test attribute.
fn production() { "1".parse::<i32>().unwrap(); }
`,
    'tests.rs': `fn check() { "1".parse::<i32>().unwrap(); }
`,
    'parser_test.rs': `fn check() { "1".parse::<i32>().unwrap(); }
`,
    'inner.rs': `#![cfg(test)]
fn check() { "1".parse::<i32>().unwrap(); }
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'lib.rs:1:rust-unwrap-in-production',
    'lib.rs:25:rust-unwrap-in-production',
  ]);
});

test(
  'C# recognizes nullable event arguments and qualified or target-typed disposable resources',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Cases.cs': [
        'class Cases {',
        '  async void Event(object sender, System.EventArgs? args) {}',
        '  async void NotAnEvent(object sender, int? value) {}',
        '  void Read(string path) {',
        '    var direct = new System.IO.FileStream(path, FileMode.Open);',
        '    FileStream target = new(path, FileMode.Open);',
        '    using System.IO.FileStream owned = new(path, FileMode.Open);',
        '    var custom = new Example.FileStream(path);',
        '    var other = new Example.StreamReader(path);',
        '  }',
        '}',
      ].join('\n'),
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'Cases.cs:3:csharp-async-void',
      'Cases.cs:5:csharp-disposable-without-using',
      'Cases.cs:6:csharp-disposable-without-using',
    ]);
  },
);

test(
  'Go Rows checks distinguish early successful returns from exhausted loops that drop Err',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'ownership.go': `package demo
import "database/sql"
type rowResult struct { Rows *sql.Rows }
type options struct { rows string }
func transferred(db *sql.DB) (*rowResult, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return nil, err }
  result := &rowResult{Rows: rows}
  for rows.Next() {}
  return result, nil
}
func inspected(db *sql.DB) (int, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return 0, err }
  columns, _ := rows.Columns()
  opts := options{rows: "ordinary field key"}
  count := len(columns) + len(opts.rows)
  for rows.Next() { count++ }
  return count, nil
}
func typeSwitch(db *sql.DB, candidate any) (bool, error) {
  switch db := candidate.(type) {
  case *Other:
    {
      rows, err := db.Query("SELECT 1")
      if err != nil { return false, err }
      for rows.Next() { return true, nil }
      return false, rows.Err()
    }
  }
  return false, nil
}
func receive(db *sql.DB, changed <-chan *Other) (int, error) {
  select {
  case db := <-changed:
    {
      rows, err := db.Query("SELECT 1")
      if err != nil { return 0, err }
      count := 0
      for rows.Next() { count++ }
      return count, nil
    }
  }
}`,
      'rows.go': `package demo
import "database/sql"
func early(db *sql.DB) (bool, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return false, err }
  for rows.Next() { return true, nil }
  return false, rows.Err()
}
func deferred(db *sql.DB) (bool, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return false, err }
  defer rows.Close()
  for rows.Next() { return true, nil }
  return false, rows.Err()
}
func closed(db *sql.DB) (bool, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return false, err }
  for rows.Next() { rows.Close(); return true, nil }
  return false, rows.Err()
}
func transfer(db *sql.DB) (*sql.Rows, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return nil, err }
  for rows.Next() { return rows, nil }
  return rows, nil
}
func dropsErr(db *sql.DB) (int, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return 0, err }
  defer rows.Close()
  count := 0
  for rows.Next() { count++ }
  return count, nil
}
func propagatesErr(db *sql.DB) (int, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return 0, err }
  count := 0
  for rows.Next() { count++ }
  return count, rows.Err()
}
func stopsEarly(db *sql.DB) (int, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return 0, err }
  defer rows.Close()
  count := 0
  for rows.Next() { count++; break }
  return count, nil
}
func custom(db *Other) (bool, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return false, err }
  for rows.Next() { return true, nil }
  return false, nil
}
func shadowedEarly(db *sql.DB, customClient *Other) (bool, error) {
  if db := customClient; db != nil {
    rows, err := db.Query("SELECT 1")
    if err != nil { return false, err }
    for rows.Next() { return true, nil }
    return false, rows.Err()
  }
  return false, nil
}
func shadowedErr(db *sql.DB, customClient *Other) (int, error) {
  for db := customClient; db != nil; {
    rows, err := db.Query("SELECT 1")
    if err != nil { return 0, err }
    defer rows.Close()
    count := 0
    for rows.Next() { count++ }
    return count, nil
  }
  return 0, nil
}
func nested(db *sql.DB, enabled bool) (bool, error) {
  if enabled {
    rows, err := db.Query("SELECT 1")
    if err != nil { return false, err }
    for rows.Next() { return true, nil }
    return false, rows.Err()
  }
  return false, nil
}`,
    });
    const rowsFindings = (await reliabilityIds(directory)).filter((item) => item.includes(':go-sql-rows-'));
    assert.deepEqual(rowsFindings, [
      'ownership.go:13:go-sql-rows-unchecked-err',
      'rows.go:4:go-sql-rows-leaked',
      'rows.go:29:go-sql-rows-unchecked-err',
      'rows.go:79:go-sql-rows-leaked',
    ]);
  },
);

test('C# async Task waits require a recognized receiver in the async body', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Service.cs': `using System;
using System.Threading.Tasks;
class Service {
    async Task<int> Read(Task<int> task) {
        await Task.Yield();
        return task.Result;
    }
    async Task Wait(global::System.Threading.Tasks.Task task) {
        task.Wait();
        await Task.Yield();
    }
    async Task<int> Inspect(Task<int> task, Other other) {
        if (task.IsCompletedSuccessfully) return task.Result;
        Func<int> get = () => task.Result;
        return other.Result;
    }
    int ReadSync(Task<int> task) {
        return task.Result;
    }
    async Task<int> AlreadyAwaited(Task<int> task) {
        await task;
        return task.Result;
    }
    async Task<int> Reassigned(Task<int> task, Task<int> other) {
        await task;
        task = other;
        return task.Result;
    }
    async Task<int> Sum(Task<int> first, Task<int> second) {
        await Task.WhenAll(first, second);
        var total = first.Result;
        return total + second.Result;
    }
    async Task<int> SumConfigured(Task<int> first, Task<int> second) {
        await Task.WhenAll(first, second).ConfigureAwait(false);
        return first.Result + second.Result;
    }
    async Task<int> PartlyAwaited(Task<int> first, Task<int> second) {
        await Task.WhenAll(first);
        return second.Result;
    }
    async Task<int> Completed(Task<int> task) {
        await task;
        status = Done;
        return task.Result;
    }
    async Task<int> Replaced(Task<int> task) {
        await task;
        Reset(ref task);
        return task.Result;
    }
    async Task<int> ReplacedAfterAll(Task<int> task, Task<int> other) {
        await Task.WhenAll(task);
        task = other;
        return task.Result;
    }
}
`,
    'Alias.cs': `using System.Threading.Tasks;
using Task = Vendor.CustomTask;
class Alias {
    async System.Threading.Tasks.Task Read(Task task) {
        task.Wait();
        await System.Threading.Tasks.Task.Yield();
    }
}
`,
    'BlockingTests.cs': `using System.Threading.Tasks;
class BlockingTests {
    async Task Read(Task task) {
        task.Wait();
        await Task.Yield();
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Service.cs:6:csharp-sync-task-wait-in-async',
    'Service.cs:9:csharp-sync-task-wait-in-async',
    'Service.cs:27:csharp-sync-task-wait-in-async',
    'Service.cs:40:csharp-sync-task-wait-in-async',
    'Service.cs:50:csharp-sync-task-wait-in-async',
    'Service.cs:55:csharp-sync-task-wait-in-async',
  ]);
});

test(
  'Kotlin runBlocking reports direct imported, aliased and qualified calls in suspend functions',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'example.kt': `import kotlinx.coroutines.runBlocking

suspend fun bad() {
    runBlocking { delay(1) }
}
suspend fun qualified() {
    kotlinx.coroutines.runBlocking { delay(1) }
}
suspend fun normal() {
    delay(1)
}
fun bridge() {
    runBlocking { delay(1) }
}
suspend fun deferred() {
    val work = { runBlocking { delay(1) } }
}
`,
      'alias.kts': `import kotlinx.coroutines.runBlocking as waitFor
suspend fun call() {
    waitFor { delay(1) }
}
`,
      'shadow.kt': `import kotlinx.coroutines.runBlocking
suspend fun withParameter(runBlocking: (() -> Unit) -> Unit) {
    runBlocking { Unit }
}
suspend fun withNamespace(kotlinx: CustomLibrary) {
    kotlinx.coroutines.runBlocking { Unit }
}
`,
    });
    const report = await checkPolyglot([directory], 'reliability');
    assert.equal(report.scannedFiles, 3);
    const script = path.join(directory, 'alias.kts');
    assert.equal((await checkPolyglot([script], 'reliability')).scannedFiles, 1);
    await assert.rejects(checkPolyglot([script], 'performance'), /Expected a directory or a .*\.rb file/);
    const filtered = await checkPolyglot([directory], 'reliability', (_root, file) => file === script);
    assert.equal(filtered.scannedFiles, 2);
    assert.deepEqual(await reliabilityIds(directory), [
      'alias.kts:3:kotlin-run-blocking-in-suspend',
      'example.kt:4:kotlin-run-blocking-in-suspend',
      'example.kt:7:kotlin-run-blocking-in-suspend',
    ]);
  },
);

test('C# Task type parameters shadow the import only in their declared scope', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Shadowed.cs': `using System.Threading.Tasks;
class Reader {
    async System.Threading.Tasks.Task Read<Task>(Task task) where Task : CustomOperation {
        task.Wait();
        await System.Threading.Tasks.Task.Yield();
    }
    async Task ReadReal(Task task) {
        task.Wait();
        await Task.Yield();
    }
}
class GenericReader<Task> where Task : CustomOperation {
    async System.Threading.Tasks.Task Read(Task task) {
        task.Wait();
        await System.Threading.Tasks.Task.Yield();
    }
    async System.Threading.Tasks.Task ReadReal(System.Threading.Tasks.Task task) {
        task.Wait();
        await System.Threading.Tasks.Task.Yield();
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Shadowed.cs:8:csharp-sync-task-wait-in-async',
    'Shadowed.cs:18:csharp-sync-task-wait-in-async',
  ]);
});

test('Kotlin shadowing stays within the relevant suspend function or class', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'scopes.kt': `import kotlinx.coroutines.runBlocking
suspend fun shadowed(runBlocking: (() -> Unit) -> Unit) {
    runBlocking { Unit }
}
suspend fun namespace(kotlinx: Vendor) {
    kotlinx.coroutines.runBlocking { Unit }
}
suspend fun imported() {
    runBlocking { Unit }
    kotlinx.coroutines.runBlocking { Unit }
}
class Shadow {
    fun runBlocking(block: () -> Unit) = block()
    suspend fun skip() { runBlocking { Unit } }
}
class Other {
    suspend fun call() { runBlocking { Unit } }
}
class Handler(private val runBlocking: (() -> Unit) -> Unit) {
    suspend fun dispatch() { runBlocking { Unit } }
}
suspend fun process(workers: List<(() -> Unit) -> Unit>) {
    for (runBlocking in workers) { runBlocking { Unit } }
}
`,
    'aliases.kt': `import kotlinx.coroutines.runBlocking as blocking
suspend fun local() {
    val blocking = { work: () -> Unit -> work() }
    blocking { Unit }
}
suspend fun direct() { blocking { Unit } }
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'aliases.kt:6:kotlin-run-blocking-in-suspend',
    'scopes.kt:9:kotlin-run-blocking-in-suspend',
    'scopes.kt:10:kotlin-run-blocking-in-suspend',
    'scopes.kt:17:kotlin-run-blocking-in-suspend',
  ]);
});

test('Kotlin imports resolve runBlocking in simple member suspend functions', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'members.kt': `import kotlinx.coroutines.runBlocking
class Loader {
    suspend fun load() { runBlocking { Unit } }
}
object Factory {
    suspend fun create() { runBlocking { Unit } }
}
interface Source {
    suspend fun read() { runBlocking { Unit } }
}
`,
    'star.kt': `import kotlinx.coroutines.*
suspend fun load() {
    runBlocking { Unit }
    coroutineScope { Unit }
}
`,
    'other.kt': `import kotlinx.coroutines.*
import vendor.runBlocking
suspend fun other() { runBlocking { Unit } }
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'members.kt:3:kotlin-run-blocking-in-suspend',
    'members.kt:6:kotlin-run-blocking-in-suspend',
    'members.kt:9:kotlin-run-blocking-in-suspend',
    'star.kt:3:kotlin-run-blocking-in-suspend',
  ]);
});

test('Kotlin import evidence excludes calls with implicit receivers', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'bridge.kt': `import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.runBlocking as waitFor
suspend fun Bridge.work() {
    runBlocking { Unit }
    waitFor { Unit }
    kotlinx.coroutines.runBlocking { Unit }
}
class Service : Bridge() {
    suspend fun work() {
        runBlocking { Unit }
    }
}
suspend fun work() {
    runBlocking { Unit }
}
`,
    'receivers.kt': `open class Bridge {
    fun runBlocking(action: () -> Unit) { action() }
}
fun Bridge.waitFor(action: () -> Unit) { action() }
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'bridge.kt:6:kotlin-run-blocking-in-suspend',
    'bridge.kt:14:kotlin-run-blocking-in-suspend',
  ]);
});

test(
  'a Kotlin parse error skips only the malformed file and keeps healthy reliability findings',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'invalid.kt': `import kotlinx.coroutines.runBlocking
suspend fun otherwiseRecognized() {
    runBlocking { Unit }
}
??? broken syntax !!!
`,
      'valid.kt': `import kotlinx.coroutines.runBlocking
suspend fun work() { runBlocking { Unit } }
`,
      'Reader.cs': `using System.Threading.Tasks;
class Reader {
    async Task Read(Task task) {
        task.Wait();
        await Task.Yield();
    }
}
`,
    });
    const report = await checkPolyglot([directory], 'reliability');
    assert.equal(report.scannedFiles, 2);
    assert.ok(Array.isArray(report.skippedFiles));
    assert.equal(report.skippedFiles.length, 1);
    assert.equal(path.basename(report.skippedFiles[0].file), 'invalid.kt');
    assert.match(report.skippedFiles[0].reason, /invalid or unsupported syntax/);
    const invalid = await checkPolyglot([path.join(directory, 'invalid.kt')], 'reliability');
    assert.equal(invalid.scannedFiles, 0);
    assert.deepEqual(invalid.findings, []);
    assert.deepEqual(invalid.skippedFiles, report.skippedFiles);
    assert.deepEqual(
      report.findings.map((finding) => [path.basename(finding.file), finding.ruleId]),
      [
        ['Reader.cs', 'csharp-sync-task-wait-in-async'],
        ['valid.kt', 'kotlin-run-blocking-in-suspend'],
      ],
    );
  },
);

test('C# static waits honor Task imports, async scopes and zero-timeout polls', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Tasks.cs': `namespace App;
using System.Threading.Tasks;
class Worker {
    async Task Read(Task task, Task[] tasks) {
        task.Wait();
        Task.WaitAll(tasks);
        Task.WaitAny(task, task);
        Task.WaitAny(tasks, 0);
        Task.WaitAll(tasks, TimeSpan.Zero);
        Action deferred = () => Task.WaitAll(tasks);
        await task;
    }
}
`,
    'Custom.cs': `using Task = Other.Task;
class Worker {
    async System.Threading.Tasks.Task Read(System.Threading.Tasks.Task[] tasks) {
        Task.WaitAny(tasks);
        System.Threading.Tasks.Task.WaitAll(tasks);
        await System.Threading.Tasks.Task.Yield();
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Custom.cs:5:csharp-sync-task-wait-in-async',
    'Tasks.cs:5:csharp-sync-task-wait-in-async',
    'Tasks.cs:6:csharp-sync-task-wait-in-async',
    'Tasks.cs:7:csharp-sync-task-wait-in-async',
  ]);
});

test('only direct resource assignments establish ownership transfer', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Owner.cs': `using System.IO;
class Owner {
    StreamReader kept;
    void Read(string path, bool save) {
        var conditional = new StreamReader(path);
        if (save) kept = conditional;
        var deferred = new StreamReader(path);
        Action store = () => kept = deferred;
        var stored = new StreamReader(path);
        kept = stored;
    }
}
`,
    'Owner.java': `import java.io.*;
class Owner {
    FileReader kept;
    void read(String path, boolean save) throws Exception {
        var conditional = new FileReader(path);
        if (save) kept = conditional;
        var deferred = new FileReader(path);
        Runnable store = () -> kept = deferred;
        var stored = new FileReader(path);
        try { inspect(stored); } finally { kept = stored; }
    }
}
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'Owner.cs:5:csharp-disposable-without-using',
    'Owner.cs:7:csharp-disposable-without-using',
    'Owner.java:5:java-resource-without-try',
    'Owner.java:7:java-resource-without-try',
  ]);
});

test(
  'Go queries can scan before returning and HTTP package shadowing starts after declaration',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'scan.go': `package demo
import "database/sql"
import "net/http"
func read(db *sql.DB) (int, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return 0, err }
  for rows.Next() {
    var id int
    if err := rows.Scan(&id); err != nil { return 0, err }
    return id, nil
  }
  return 0, rows.Err()
}
func transferred(db *sql.DB) (bool, error) {
  rows, err := db.Query("SELECT 1")
  if err != nil { return false, err }
  for rows.Next() { release(rows); return true, nil }
  return false, rows.Err()
}
func fetch(req *http.Request) {
  http.Get(url)
  http := custom
  if ready { http.Get(url) }
}
func another(req *http.Request) {
  if ready { http.Get(url) }
  var http = custom
  http.Get(url)
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'scan.go:5:go-sql-rows-leaked',
      'scan.go:21:go-http-call-without-deadline',
      'scan.go:26:go-http-call-without-deadline',
    ]);
  },
);

test('Python default constructors must refer to mutable builtins', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'defaults.py': `def record(xs=list(), ids=set(), options=dict(), other=vendor.list()):
    xs.append(1)
    ids.add(1)
    options["k"] = 1
    other.append(1)
`,
    'shadowed.py': `from vendor import list
def record(xs=list()):
    xs.append(1)
`,
  });
  assert.deepEqual(await reliabilityIds(directory), [
    'defaults.py:2:python-mutated-mutable-default',
    'defaults.py:3:python-mutated-mutable-default',
    'defaults.py:4:python-mutated-mutable-default',
  ]);
});

test(
  'Kotlin resolves local interface members before accepting an imported coroutine bridge',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'loader.kt': `import kotlinx.coroutines.runBlocking
interface Loader { suspend fun load() }
class Worker : Loader {
    override suspend fun load() { runBlocking { Unit } }
}
interface Bridge {
    fun runBlocking(work: () -> Unit) = work()
}
class Custom : Bridge {
    suspend fun load() { runBlocking { Unit } }
}
class Unknown : External {
    suspend fun load() { runBlocking { Unit } }
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), ['loader.kt:4:kotlin-run-blocking-in-suspend']);
  },
);

test(
  'Java resolves qualified and wildcard date types but honors explicit vendor imports',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Dates.java': `import java.text.*;
class Dates {
    static final SimpleDateFormat FORMAT = new SimpleDateFormat();
    String read() { return FORMAT.format(new java.util.Date()); }
}
`,
      'Other.java': `import java.text.*;
import vendor.SimpleDateFormat;
class Other {
    static final SimpleDateFormat VENDOR = new SimpleDateFormat();
    static final java.text.SimpleDateFormat FORMAT = new java.text.SimpleDateFormat();
    String read() { return FORMAT.format(new java.util.Date()); }
    String skip() { return VENDOR.format(new java.util.Date()); }
}
`,
    });
    assert.deepEqual(await reliabilityIds(directory), [
      'Dates.java:4:java-shared-date-format',
      'Other.java:6:java-shared-date-format',
    ]);
  },
);
