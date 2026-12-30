import assert from 'node:assert/strict';
import test from 'node:test';
import { checkPolyglot } from '../../lib/performance/polyglot.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { tempProject } from '../shared/temp-project.js';

async function matches(directory: string, ruleId: string) {
  const result = await checkPolyglot([directory]);
  assert.equal(result.skippedFiles, 0);
  return result.findings.filter((finding) => finding.ruleId === ruleId);
}

test('requests HEAD and OPTIONS follow visible module aliases', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'service.py': `import requests
import requests as client
async def check(url):
    requests.head(url)
    requests.options(url)
    client.get(url)
    client.options(url)
    work = lambda: client.head(url)
async def local(client, url):
    client.options(url)
async def replaced(url):
    client = Other()
    client.head(url)
async def parameter_default(url, callback=client.head):
    client.get(url)
async def shadowed(url):
    from transport import client
    client.get(url)`,
    'nested.py': `def helper():
    import requests
async def unrelated(requests_client):
    requests.get("url")`,
  });
  const found = await matches(directory, 'python-sync-requests-in-async');
  assert.deepEqual(
    found.map(({ line }) => line),
    [4, 5, 6, 7, 15],
  );
});

test('generator advice requires a synchronous comprehension and a builtin aggregate', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'aggregates.py': `async def totals(rows, stream):
    sum([value async for value in stream])
    sum([await load(value) for value in rows])
    max([value for value in rows], default=0)
    any([ok(row) for row in rows])
def custom(sum, rows):
    sum([value for value in rows])
def named(rows):
    def max(values): return values
    max([value for value in rows])
def assigned(rows):
    any = consume_list
    any([value for value in rows])
def imported(rows):
    from aggregations import sum
    sum([value for value in rows])
def ordinary(rows):
    from builtins import sum
    sum([value for value in rows])`,
  });
  const found = await matches(directory, 'python-unbounded-comprehension');
  assert.deepEqual(
    found.map(({ line }) => line),
    [4, 5, 19],
  );
});

test('Python ORM loop advice accounts for lazy query construction', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'queries.py': `def users(session, ids):
    for user_id in ids:
        pending = session.query(User)
        related = Order.objects.filter(user_id=user_id)
        profile = Profile.objects.get(pk=user_id)
    return session.query(User)`,
  });
  const found = await matches(directory, 'python-n-plus-one-orm-loop');
  assert.deepEqual(
    found.map(({ line }) => line),
    [3, 4, 5],
  );
  assert.match(found[0].message, /lazy/i);
});

test('Ruby collection aliases keep the model and loop-item guards', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'orders.rb': `class Order < ApplicationRecord; end
ids.collect { |id| Order.find(id) }
ids.collect_concat { |id| Order.find_by(id: id) }
ids.collect { |id| Order.find(fixed) }
ids.collect { |id| Cache.find(id) }`,
  });
  const found = await matches(directory, 'ruby-active-record-query-in-loop');
  assert.deepEqual(
    found.map(({ line }) => line),
    [2, 3],
  );
});

test('JDBC large updates retain typed statement provenance', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'Updates.java': `import java.sql.Statement;
class Updates {
  void apply(Statement statement, java.sql.PreparedStatement prepared, Other client, String[] rows) throws Exception {
    for (String row : rows) {
      statement.executeLargeUpdate(row);
      prepared.executeLargeUpdate();
      client.executeLargeUpdate(row);
    }
  }
}`,
  });
  const found = await matches(directory, 'java-jdbc-query-in-loop');
  assert.deepEqual(
    found.map(({ line }) => line),
    [5, 6],
  );
});

test('C# only recommends accumulation across repeated iterations', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'Example.cs': `class Example {
  void Format(string[] rows) {
    string total = "";
    foreach (var row in rows) {
      string local = row;
      local += "!";
      local = local + row;
      total += row;
      foreach (var suffix in rows) {
        local += suffix;
      }
    }
  }
}`,
  });
  const found = await matches(directory, 'csharp-string-concat-in-loop');
  assert.deepEqual(
    found.map(({ line }) => line),
    [8, 10],
  );
});

test('Go query checks distinguish SQL from non-database execution', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'queries.go': `package demo
import "database/sql"
func run(db *sql.DB, batch redis.Pipeliner, rows []string, auxiliary context.Context, ctx context.Context) {
  for _, row := range rows {
    db.Exec(row)
    db.QueryContext(ctx, row)
    batch.Exec(ctx)
    other.Exec(ctx)
    store.Query("SELECT 1")
    stmt.QueryRow(row)
    batch.Exec(context.Background())
    batch.Exec(auxiliary)
  }
}
func selectQuery(db *sql.DB, ctx string) {
  for running { db.Query(ctx) }
}
func submit(pipe redis.Pipeliner) {
  scope := context.Background()
  for running { pipe.Exec(scope) }
}
func localQuery(db *sql.DB, ctx context.Context) {
  for running {
    ctx := "SELECT 1"
    db.Query(ctx)
  }
}`,
  });
  const found = await matches(directory, 'go-sql-query-in-loop');
  assert.deepEqual(
    found.map(({ line }) => line),
    [5, 6, 9, 10, 16, 25],
  );
});

test('Go regexp shadowing is limited to the containing scopes', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'patterns.go': `package demo
import "regexp"
func parse(rows []string) {
  for range rows {
    regexp.MustCompile("real")
    if ok {
      regexp := other
      regexp.MustCompile("custom")
    }
    regexp.Compile("also real")
  }
  for _, regexp := range clients {
    regexp.Compile("client")
  }
  for range rows {
    if regexp := custom; ok {
      regexp.Compile("inside")
    }
    regexp.Compile("real again")
  }
}`,
  });
  const found = await matches(directory, 'go-fixed-regexp-in-loop');
  assert.deepEqual(
    found.map(({ line }) => line),
    [5, 10, 19],
  );
});

test('Rust regex imports and declarations stay inside their module', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'patterns.rs': `mod local {
  struct Regex;
  fn custom() { loop { Regex::new("local"); } }
}
mod parser {
  use regex::Regex;
  fn parse() { loop { Regex::new("literal"); } }
}
mod outside {
  fn opaque() { loop { Regex::new("unknown"); } }
}`,
  });
  const found = await matches(directory, 'rust-fixed-regex-in-loop');
  assert.deepEqual(
    found.map(({ line }) => line),
    [7],
  );
});
