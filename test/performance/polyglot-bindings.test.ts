import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { checkPolyglot } from '../../lib/performance/polyglot.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { tempProject } from '../shared/temp-project.js';

async function matches(directory: string): Promise<string[]> {
  const result = await checkPolyglot([directory]);
  assert.equal(result.skippedFiles, 0);
  return result.findings.map(({ file, line, ruleId }) => `${path.basename(file)}:${line} ${ruleId}`);
}

test('Eloquent lookups use the imported model name and either foreach binding', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'Controller.php': String.raw`<?php
namespace App\Http;
use App\Models\User as Person;
use App\Models\Order;
use Vendor\Cache;
foreach ($users as $key => $id) {
  Person::find($id);
  Order::findOrFail($key);
  User::find($id);
  Order::find($fixed);
  Cache::find($id);
}
namespace Other;
foreach ($users as $id) { Order::find($id); }`,
  });
  assert.deepEqual(await matches(directory), [
    'Controller.php:7 php-eloquent-query-in-loop',
    'Controller.php:8 php-eloquent-query-in-loop',
  ]);
});

test('Rails lookups require a visible model in the same application and scan', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'app/models/order.rb': 'class Order < ApplicationRecord; end',
    'app/models/cache.rb': 'class Cache < ApplicationRecord; def self.find(id); end; end',
    'app/controllers/orders.rb': `class OrdersController
  def load(ids)
    ids.map { |id| Order.find(id) }
    ids.flat_map { |id| Order.find_by(id: id) }
    for id in ids do
      Order.find(id)
      Cache.find(id)
      Memory.find(id)
    end
  end
end`,
    'app/services/shadowed.rb': 'class Order; end\nids.map { |id| Order.find(id) }',
    'other/app/controllers/other.rb': 'ids.map { |id| Order.find(id) }',
  });
  assert.deepEqual(await matches(directory), [
    'orders.rb:3 ruby-active-record-query-in-loop',
    'orders.rb:4 ruby-active-record-query-in-loop',
    'orders.rb:6 ruby-active-record-query-in-loop',
  ]);
  assert.deepEqual(await matches(path.join(directory, 'app/controllers')), []);
});

test('EF query receivers resolve to context fields or method parameters', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'Controller.cs': `using Microsoft.EntityFrameworkCore;
class Controller {
  private readonly AppDbContext _db;
  int Count() => _db.Users.ToList().Count;
  int Other(StoreDbContext ctx) => ctx.Rows.ToList().Count;
  int Fake(Cache _db) => _db.Users.ToList().Count;
  void Visit(string[] ids) {
    foreach(var id in ids) {
      _db.Users.Where(u => u.Id == id).ToList();
      _db.Users.First(u => u.Id == id);
      cache.Users.First(u => u.Id == id);
    }
  }
}`,
  });
  assert.deepEqual(await matches(directory), [
    'Controller.cs:4 csharp-ef-count-materialized',
    'Controller.cs:5 csharp-ef-count-materialized',
    'Controller.cs:9 csharp-ef-query-in-loop',
    'Controller.cs:10 csharp-ef-query-in-loop',
  ]);
});

test(
  'Java wildcard imports admit JDBC locals and resources but respect explicit imports',
  nativeOnly,
  async (context) => {
    const directory = tempProject(context, {
      'Queries.java': `import java.sql.*;
import java.util.regex.*;
class Queries {
  void run(Connection db, Statement statement, int n) throws Exception {
    PreparedStatement local = db.prepareStatement("foo");
    try (java.sql.Statement resource = db.createStatement()) {
      for(int i = 0; i < n; i++) {
        Pattern.compile("abc");
        statement.executeQuery("foo");
        local.execute();
        resource.executeUpdate("foo");
      }
    }
  }
}`,
      'Other.java': `import java.sql.*;
import java.util.regex.*;
import vendor.Statement;
import vendor.Pattern;
class Other {
  void run(Statement stmt) {
    while (next()) { stmt.execute(); Pattern.compile("abc"); }
  }
}`,
    });
    assert.deepEqual(await matches(directory), [
      'Queries.java:8 java-fixed-regex-in-loop',
      'Queries.java:9 java-jdbc-query-in-loop',
      'Queries.java:10 java-jdbc-query-in-loop',
      'Queries.java:11 java-jdbc-query-in-loop',
    ]);
  },
);

test('Rust fan-out exempts local library handles and keeps unrelated constructors', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'tasks.rs': `mod app {
  use std::sync::{Arc, mpsc};
  fn run(existing: Arc<Pool>) {
    let pool = Arc::new(Pool::new());
    let (tx, rx) = mpsc::channel::<String>();
    let direct = std::sync::Arc::new(Pool::new());
    let custom = custom::Arc::new(Pool::new());
    for _ in 0..4 {
      let one = pool.clone();
      let two = tx.clone();
      let three = existing.clone();
      let four = direct.clone();
      let five = custom.clone();
      tokio::spawn(async move { use_handles(one, two, three, four, five).await });
    }
  }
}`,
  });
  assert.deepEqual(await matches(directory), ['tasks.rs:13 rust-clone-in-loop']);
});

test(
  'Python aliases and local bindings distinguish stdlib calls from unrelated methods',
  nativeOnly,
  async (context) => {
    const directory = tempProject(context, {
      'worker.py': `import time as timer, re as regex
async def run():
    timer.sleep(2)
    for item in items:
        regex.compile('foo')
        re.compile('foo')
    time.sleep(2)
async def shadowed(timer):
    regex = obj
    timer.sleep(2)
    for item in items:
        regex.compile('foo')
def minimum(items):
    return min([n for n in items], key=abs, default=0)
def maximum(items):
    return max([n for n in items], key=abs)`,
    });
    assert.deepEqual(await matches(directory), [
      'worker.py:3 python-blocking-sleep-in-async',
      'worker.py:5 python-fixed-regex-in-loop',
      'worker.py:14 python-unbounded-comprehension',
      'worker.py:16 python-unbounded-comprehension',
    ]);
  },
);

test('String accumulation follows lexical declarations and ignores numeric siblings', nativeOnly, async (context) => {
  const directory = tempProject(context, {
    'join.go': `package main
func collect(acc string, items []string) {
  msg := "prefix"
  for _, item := range items {
    msg += item
    acc += item
  }
  {
    msg := 0
    for _, item := range items { msg += len(item) }
  }
  for acc := 0; acc < 10; acc++ { acc += 2 }
}`,
    'Join.cs': `class Join {
  void Collect(string acc, string[] items) {
    { string count = "x"; }
    {
      int count = 0;
      string output = "prefix";
      foreach(var item in items) {
        count += item.Length;
        output += item;
        acc += item;
      }
    }
  }
}`,
    'Join.java': `class Join {
  void collect(String acc, String[] items) {
    { String count = "x"; }
    {
      int count = 0;
      String output = "prefix";
      for (String item : items) {
        count += item.length();
        output += item;
        acc += item;
      }
    }
  }
}`,
  });
  assert.deepEqual(await matches(directory), [
    'Join.cs:9 csharp-string-concat-in-loop',
    'Join.cs:10 csharp-string-concat-in-loop',
    'join.go:5 go-string-concat-in-loop',
    'join.go:6 go-string-concat-in-loop',
    'Join.java:9 java-string-concat-in-loop',
    'Join.java:10 java-string-concat-in-loop',
  ]);
});
