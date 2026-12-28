import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { checkPolyglot } from '../../lib/performance/polyglot.js';
import type { FileMap } from '../types/project-files.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

function fixture(context: TestContext, files: FileMap): string {
  const directory = tempDirectory(context, 'loadwise perf polyglot v2 ');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  for (const [name, content] of Object.entries(files)) fs.writeFileSync(path.join(directory, name), content);
  return directory;
}

const perfRulesDir = packagePath('polyglot/performance/rules');

test(
  'Fixed Java flags and C# string accumulator declarations respect expression types',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Flags.java': `import java.util.regex.Pattern;
class Flags {
  void read() {
    while (more()) {
      Pattern.compile("x", Pattern.CASE_INSENSITIVE);
      Pattern.compile("x", true ? 1 : 2);
      Pattern.compile("x", Pattern.flags());
    }
  }
}`,
      'Strings.cs': `using System;
class Strings {
  void Join(String first, string[] rows) {
    System.String second = "";
    var third = "";
    var count = 0;
    var fourth = string.Empty;
    foreach (var row in rows) {
      first += row;
      second += row;
      third += row;
      fourth += row;
      count += row.Length;
    }
  }
}`,
    });
    const { findings } = await checkPolyglot([directory]);
    assert.deepEqual(findings.map(({ ruleId, line }) => `${ruleId}:${line}`).sort(), [
      'csharp-string-concat-in-loop:10',
      'csharp-string-concat-in-loop:11',
      'csharp-string-concat-in-loop:12',
      'csharp-string-concat-in-loop:9',
      'java-fixed-regex-in-loop:5',
    ]);
  },
);
const expectedNewRules: Record<string, readonly string[]> = {
  'python.yml': ['python-n-plus-one-orm-loop', 'python-unbounded-comprehension'],
  'go.yml': ['go-sql-query-in-loop', 'go-string-concat-in-loop'],
  'java.yml': ['java-string-concat-in-loop', 'java-jdbc-query-in-loop'],
  'csharp.yml': ['csharp-string-concat-in-loop'],
  'rust.yml': ['rust-clone-in-loop', 'rust-format-in-loop'],
};

test('csharp-async-void lives in the reliability polyglot rules only', () => {
  const reliabilityRules = packagePath('polyglot/reliability/rules/csharp.yml');
  assert.ok(fs.readFileSync(reliabilityRules, 'utf8').includes('id: csharp-async-void'));
  assert.ok(!fs.readFileSync(path.join(perfRulesDir, 'csharp.yml'), 'utf8').includes('id: csharp-async-void'));
});

test('performance polyglot rule YAML files contain all Phase 5 rule IDs', () => {
  for (const [file, ruleIds] of Object.entries(expectedNewRules)) {
    const content = fs.readFileSync(path.join(perfRulesDir, file), 'utf8');
    for (const id of ruleIds) {
      assert.ok(content.includes(`id: ${id}`), `Expected ${id} in ${file}`);
    }
  }
});

test('Java JDBC loop findings require a JDBC receiver', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Queries.java': `import java.sql.Statement;
class Queries {
    void run(Statement statement, java.sql.PreparedStatement prepared, java.util.concurrent.Executor executor,
        VendorClient client, Runnable task, String[] items) throws Exception {
        for (String item : items) {
            statement.executeUpdate(item);
            prepared.execute();
            executor.execute(task);
            client.executeQuery(item);
        }
    }
}
`,
    'Other.java': `class Other {
    interface Statement { void execute(String text); }
    void run(Statement custom, String[] items) {
        for (String item : items) custom.execute(item);
    }
}
`,
    'EnumShadow.java': `import java.sql.Statement;
class EnumShadow {
    enum Statement { INSTANCE; void execute(String text) {} }
    void run(Statement statement, String[] items) {
        for (String item : items) statement.execute(item);
    }
}
`,
    'GenericShadow.java': `import java.sql.Statement;
class GenericShadow {
    interface Client { void execute(String text); }
    <Statement extends Client> void run(Statement statement, String[] items) {
        for (String item : items) statement.execute(item);
    }
}
`,
  });
  const { findings } = await checkPolyglot([directory]);
  assert.deepEqual(
    findings
      .filter(({ ruleId }) => ruleId === 'java-jdbc-query-in-loop')
      .map(({ file, line }) => [path.basename(file), line]),
    [
      ['Queries.java', 6],
      ['Queries.java', 7],
    ],
  );
});

test(
  'Phase 5 Python, Go, Java, C# and Rust performance rules detect anti-patterns and ignore safe code',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'queries.py': `def load_users(ids, session, counts):
    for uid in ids:
        session.query(uid)
    total = sum([x * 2 for x in counts])
    gen_total = sum(x * 2 for x in counts)
    return total + gen_total
`,
      'loop.go': `package demo
import "database/sql"
func load(db *sql.DB, ids []string) string {
    out := ""
    sum := 0
    for i, id := range ids {
        db.Query("SELECT * FROM users WHERE id = $1", id)
        out += id
        sum += i
    }
    return out
}
`,
      'Loop.java': `import java.sql.Statement;
class Loop {
    String build(Statement stmt, String[] items) throws Exception {
        String acc = "";
        int count = 0;
        for (String item : items) {
            acc += item;
            count += 1;
            stmt.executeQuery("SELECT 1");
        }
        return acc + count;
    }
}
`,
      'AsyncSample.cs': `using System;
using System.Threading.Tasks;
class AsyncSample {
    async void BadWork() {
        await Task.Delay(1);
    }
    async void OnClick(object sender, EventArgs e) {
        await Task.Delay(1);
    }
    string Join(string[] items) {
        string acc = "";
        foreach (var item in items) {
            acc += item;
        }
        return acc;
    }
}
`,
      'items.rs': `fn collect(items: &[String]) -> Vec<String> {
    let mut out = Vec::new();
    for item in items {
        let s = format!("{}", item);
        out.push(s.clone());
    }
    out
}
`,
    });

    const result = await checkPolyglot([directory]);
    assert.equal(result.scannedFiles, 5);
    const foundIds = result.findings.map((finding) => finding.ruleId).sort();
    assert.deepEqual(foundIds, [
      'csharp-string-concat-in-loop',
      'go-sql-query-in-loop',
      'go-string-concat-in-loop',
      'java-jdbc-query-in-loop',
      'java-string-concat-in-loop',
      'python-n-plus-one-orm-loop',
      'python-unbounded-comprehension',
      'rust-clone-in-loop',
      'rust-format-in-loop',
    ]);
    const reliability = await checkPolyglot([directory], 'reliability');
    assert.deepEqual(
      reliability.findings.map((finding) => finding.ruleId),
      ['csharp-async-void'],
    );
  },
);

test(
  'regression: rust-clone-in-loop skips a clone handed to a move closure and keeps other clones',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'workers.rs': `fn start(pool: std::sync::Arc<Pool>, sender: std::sync::mpsc::Sender<u32>, names: Vec<String>) {
    for index in 0..4 {
        let sender = sender.clone();
        let shared = pool.clone();
        std::thread::spawn(move || {
            let _ = (&shared, sender.send(index));
        });
    }
    for name in &names {
        let copy = names.clone();
        consume(copy);
    }
}
`,
    });

    const result = await checkPolyglot([directory]);
    assert.deepEqual(
      result.findings.map((finding) => ({ ruleId: finding.ruleId, line: finding.line })),
      [{ ruleId: 'rust-clone-in-loop', line: 10 }],
    );
    assert.match(result.findings[0].message, /can allocate on every iteration/);
  },
);

test('regression: python-unbounded-comprehension catches sum with positional or keyword start and leaves generators and list consumers quiet', async (context) => {
  const directory = fixture(context, {
    'agg.py': `def totals(items):
    a = sum([x for x in items])
    b = sum([x for x in items], 0)
    c = sum([x for x in items], start=0)
    d = sum((x for x in items), 0)
    e = sum(x for x in items)
    f = len([x for x in items])
    g = sorted([x for x in items])
    h = sum([x for x in items], items.pop())
    return a, b, c, d, e, f, g, h
`,
  });

  const result = await checkPolyglot([directory]);
  assert.deepEqual(
    result.findings.map((finding) => ({ ruleId: finding.ruleId, line: finding.line })),
    [
      { ruleId: 'python-unbounded-comprehension', line: 2 },
      { ruleId: 'python-unbounded-comprehension', line: 3 },
      { ruleId: 'python-unbounded-comprehension', line: 4 },
      { ruleId: 'python-unbounded-comprehension', line: 9 },
    ],
  );
  assert.match(
    result.findings[3].message,
    /does not affect the iterated data or any other state the comprehension reads/,
  );
});

test(
  'regression: csharp-string-concat-in-loop ignores numeric dictionary accumulation with string keys',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Counts.cs': `using System.Collections.Generic;
class Counts {
    string Build(string[] items, Dictionary<string, int> counts) {
        string result = "";
        int total = 0;
        for (int i = 0; i < items.Length; i++) {
            counts["total"] = counts["total"] + 1;
            counts["total"] += 1;
            total = total + counts["total"] + 1;
            result = result + "next";
            result += "next";
        }
        return result;
    }
}
`,
    });

    const result = await checkPolyglot([directory]);
    assert.deepEqual(
      result.findings.map((finding) => ({ ruleId: finding.ruleId, line: finding.line })),
      [
        { ruleId: 'csharp-string-concat-in-loop', line: 10 },
        { ruleId: 'csharp-string-concat-in-loop', line: 11 },
      ],
    );
  },
);

test(
  'EF Core terminal queries using foreach keys are reported separately from query construction',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Store.cs': `using Microsoft.EntityFrameworkCore;
class Store : DbContext {
  public DbSet<Order> Orders { get; set; }
  public async Task Load(int[] ids, List<Order> cache) {
    foreach (var id in ids) {
      var row = await Orders.FirstOrDefaultAsync(order => order.Id == id);
      var pending = Orders.Where(order => order.Id == id);
      var unrelated = cache.FirstOrDefault(order => order.Id == id);
      var constant = await Orders.FirstOrDefaultAsync(order => order.id == 1);
      var filtered = await Orders.Where(order => order.Id == id).ToListAsync();
      var label = await Orders.FirstOrDefaultAsync(order => nameof(id) == order.Name);
    }
    var batch = await Orders.Where(order => ids.Contains(order.Id)).ToListAsync();
  }
  public void Shadowed(int[] ids, List<List<Order>> batches) {
    foreach (var Orders in batches) {
      foreach (var id in ids) {
        _ = Orders.FirstOrDefault(order => order.Id == id);
      }
    }
  }
}
class Order { public int Id; public int id; public string Name = ""; }`,
    });
    const found = (await checkPolyglot([directory])).findings.filter(
      ({ ruleId }) => ruleId === 'csharp-ef-query-in-loop',
    );
    assert.deepEqual(
      found.map(({ line }) => line),
      [6, 10],
    );
  },
);

test(
  'EF Core DbSet counts after materialization are distinguished from in-memory counts',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Store.cs': `using System.Collections.Generic;
using Microsoft.EntityFrameworkCore;
class Store : DbContext {
  public DbSet<Order> Orders { get; set; }
  private DbSet<Order> records;
  int Slow() => Orders.ToList().Count;
  int SlowField() => records.ToArray().Length;
  int Fast() => Orders.Count();
  int Local(List<Order> rows) => rows.ToList().Count;
  int Shadowed(List<Order> Orders) => Orders.ToList().Count;
  int SlowCall() => Orders.ToList().Count();
  async Task<int> SlowAsync() => (await Orders.ToListAsync()).Count();
  int LocalPredicate() => Orders.ToList().Count(order => ClientOnlyCheck(order));
  async Task<int> LocalPredicateAsync() => (await Orders.ToListAsync()).Count(order => ClientOnlyCheck(order));
  void LoopShadowed(List<List<Order>> batches) {
    foreach (var Orders in batches) {
      _ = Orders.ToList().Count;
    }
  }
  bool ClientOnlyCheck(Order order) => true;
}
class Order {}`,
    });
    const result = await checkPolyglot([directory]);
    assert.deepEqual(
      result.findings.filter(({ ruleId }) => ruleId === 'csharp-ef-count-materialized').map(({ line }) => line),
      [6, 7, 11, 12],
    );
  },
);

test('Ruby and PHP ORM lookups require proof in their own namespace', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'namespaces.rb': `module Sales
  class Order < ActiveRecord::Base; end
  def load(ids)
    ids.each { |id| Order.find(id) }
  end
end
module Cache
  class Order; end
  def load(ids)
    ids.each { |id| Order.find(id) }
  end
end`,
    'bracketed.php': `<?php
namespace Sales {
  use Illuminate\\Database\\Eloquent\\Model as Record;
  class Order extends Record {}
  function load($ids) { foreach ($ids as $id) { Order::find($id); } }
}
namespace Cache {
  class Record {}
  class Order extends Record {}
  function load($ids) { foreach ($ids as $id) { Order::find($id); } }
}
namespace Regional {
  class Order extends \\Illuminate\\Database\\Eloquent\\Model {}
  function load($ids) { foreach ($ids as $id) { Order::find($id); } }
}
namespace Other {
  class Order extends Illuminate\\Database\\Eloquent\\Model {}
  function load($ids) { foreach ($ids as $id) { Order::find($id); } }
}`,
    'semicolon.php': `<?php
namespace Sales;
use Illuminate\\Database\\Eloquent\\Model as Record;
class Order extends Record {}
function load($ids) { foreach ($ids as $id) { Order::find($id); } }
namespace Cache;
class Record {}
class Order extends Record {}
function load($ids) { foreach ($ids as $id) { Order::find($id); } }`,
    'global.php': `<?php
class Order extends Illuminate\\Database\\Eloquent\\Model {}
function load($ids) { foreach ($ids as $id) { Order::find($id); } }`,
  });
  const scan = await checkPolyglot([directory]);
  assert.deepEqual(
    scan.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
    [
      ['bracketed.php', 5, 'php-eloquent-query-in-loop'],
      ['bracketed.php', 14, 'php-eloquent-query-in-loop'],
      ['global.php', 3, 'php-eloquent-query-in-loop'],
      ['namespaces.rb', 4, 'ruby-active-record-query-in-loop'],
      ['semicolon.php', 5, 'php-eloquent-query-in-loop'],
    ],
  );
});

test('Ruby and PHP ORM lookups skip local class methods and deferred Ruby lambdas', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'overrides.php': `<?php
use Illuminate\\Database\\Eloquent\\Model as EloquentRecord;
class LocalOrder extends EloquentRecord {
  public static function find($id) { return null; }
}
trait LocalLookup { public static function find($id) { return null; } }
trait Label { public static function label() { return 'order'; } }
class TraitOrder extends EloquentRecord { use Label, LocalLookup; }
class Order extends EloquentRecord { use Label; }
foreach ($ids as $id) {
  LocalOrder::find($id);
  LocalOrder::findOrFail($id);
  TraitOrder::find($id);
  TraitOrder::findOrFail($id);
  Order::find($id);
}`,
    'namespaced-traits.php': `<?php
namespace Sales;
trait Lookup { public static function find($id) { return null; } }
class Order extends \\Illuminate\\Database\\Eloquent\\Model { use Lookup; }
foreach ($ids as $id) { Order::find($id); }
namespace Catalog;
trait Lookup { public static function label() { return 'order'; } }
class Order extends \\Illuminate\\Database\\Eloquent\\Model { use Lookup; }
foreach ($ids as $id) { Order::find($id); }`,
    'overrides.rb': `class LocalOrder < ActiveRecord::Base
  def self.find(id); nil; end
  class << self
    def find_by(id); nil; end
  end
end
class Order < ActiveRecord::Base
  def find(id); nil; end
end
class NamedOrder < ActiveRecord::Base
  def NamedOrder.find(id); nil; end
end
ids.each do |id|
  LocalOrder.find(id)
  LocalOrder.find_by(order_id: id)
  -> { Order.find(id) }
  lambda { Order.find(id) }
  proc { Order.find(id) }
  Kernel.proc { Order.find(id) }
  eager.proc { Order.find(id) }
  NamedOrder.find(id)
  Order.find(id)
  Order.find_by(order_id: id)
end`,
  });
  const scan = await checkPolyglot([directory]);
  assert.deepEqual(
    scan.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
    [
      ['namespaced-traits.php', 9, 'php-eloquent-query-in-loop'],
      ['overrides.php', 12, 'php-eloquent-query-in-loop'],
      ['overrides.php', 14, 'php-eloquent-query-in-loop'],
      ['overrides.php', 15, 'php-eloquent-query-in-loop'],
      ['overrides.rb', 20, 'ruby-active-record-query-in-loop'],
      ['overrides.rb', 22, 'ruby-active-record-query-in-loop'],
      ['overrides.rb', 23, 'ruby-active-record-query-in-loop'],
    ],
  );
});

test('standalone Ruby and PHP packs require a visible ORM model and a loop key', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'orders.rb': `class Order < ActiveRecord::Base
end
def load(ids, memory, fixed)
  ids.each do |id|
    Order.find(id)
    Order.find_by(order_id: id)
    Order.find(fixed)
    memory.find { |row| row.id == id }
  end
  Order.find(ids.first)
end`,
    'orders.php': `<?php
use Illuminate\\Database\\Eloquent\\Model as EloquentRecord;
class Order extends EloquentRecord {}
class Memory { public static function find($id) {} }
function load($ids, $cache, $fixed) {
  foreach ($ids as $id) {
    Order::find($id);
    Order::find($fixed);
    Memory::find($id);
    $cache->find($id);
  }
  Order::find($ids[0]);
}`,
  });
  const scan = await checkPolyglot([directory]);
  assert.equal(scan.scannedFiles, 2);
  assert.deepEqual(
    scan.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
    [
      ['orders.php', 7, 'php-eloquent-query-in-loop'],
      ['orders.rb', 5, 'ruby-active-record-query-in-loop'],
      ['orders.rb', 6, 'ruby-active-record-query-in-loop'],
    ],
  );
  const cli = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', 'orders.php', 'orders.rb', '--json'],
    {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0' },
    },
  );
  assert.equal(cli.status, 1, cli.stderr);
  const report: { scannedFiles: number; findings: { ruleId: string }[] } = JSON.parse(cli.stdout);
  assert.equal(report.scannedFiles, 2);
  assert.deepEqual(
    report.findings.map(({ ruleId }) => ruleId),
    scan.findings.map(({ ruleId }) => ruleId),
  );
});

test('a PHP or Ruby syntax error skips that file and drops its findings', nativeOnly, async (context) => {
  const ruby = `class Order < ActiveRecord::Base
end
def load(ids)
  ids.each do |id|
    Order.find(id)
  end
end
`;
  const php = `<?php
use Illuminate\\Database\\Eloquent\\Model as EloquentRecord;
class Order extends EloquentRecord {}
function load($ids) {
  foreach ($ids as $id) {
    Order::find($id);
  }
}
`;
  const directory = fixture(context, {
    'valid.rb': ruby,
    'valid.php': php,
    'broken.rb': ruby + 'x = )\n',
    'broken.php': php + 'function broken() { return ???; }\n',
  });
  const scan = await checkPolyglot([directory]);
  assert.equal(scan.scannedFiles, 2);
  assert.deepEqual(
    scan.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
    [
      ['valid.php', 6, 'php-eloquent-query-in-loop'],
      ['valid.rb', 5, 'ruby-active-record-query-in-loop'],
    ],
  );
  assert.ok(scan.skippedFiles);
  assert.deepEqual(
    scan.skippedFiles
      .map(({ file, reason }) => [path.basename(file), /invalid or unsupported syntax/.test(reason)])
      .sort(),
    [
      ['broken.php', true],
      ['broken.rb', true],
    ],
  );
});

test(
  'Java and C# loop concatenation distinguishes direct string operands from numeric computations',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Loop.java': `class Loop {
  void scan(String prefix) {
    int total = 0;
    String result = "";
    for (;;) {
      total = total + Integer.parseInt("2");
      result = result + "next";
      result = result + Integer.parseInt("2");
      prefix = prefix + "next";
    }
  }
}`,
      'Loop.cs': `class Loop {
  void Scan(string prefix) {
    int total = 0;
    string result = "";
    for (;;) {
      total = total + int.Parse("2");
      total = total + "key".Length;
      result = result + "next";
      result = result + int.Parse("2");
      prefix = prefix + @"next";
    }
  }
}`,
    });
    const result = await checkPolyglot([directory]);
    const actual = result.findings
      .filter(({ ruleId }) => ruleId.endsWith('-string-concat-in-loop'))
      .map(({ ruleId, line }) => `${ruleId}:${line}`)
      .sort();
    assert.deepEqual(actual, [
      'csharp-string-concat-in-loop:10',
      'csharp-string-concat-in-loop:8',
      'csharp-string-concat-in-loop:9',
      'java-string-concat-in-loop:7',
      'java-string-concat-in-loop:8',
      'java-string-concat-in-loop:9',
    ]);
  },
);

test('rust-clone-in-loop requires an unshadowed handle captured by move', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'capture.rs': `fn start(pool: Arc<Pool>, names: Vec<String>) {
    for index in 0..4 {
        let handle = pool.clone();
        std::thread::spawn(move || use_handle(handle));
        let copy = names.clone();
        std::thread::spawn(move || consume(copy));
        let other = pool.clone();
        let other = index;
        std::thread::spawn(move || consume(other));
        let worker = pool.clone();
        run(move |worker| consume(worker));
    }
    for pool in names {
        let handle = pool.clone();
        std::thread::spawn(move || consume(handle));
    }
}
fn shadow(pool: Arc<Pool>, names: Vec<String>) {
    let pool = names;
    for _ in 0..4 {
        let handle = pool.clone();
        std::thread::spawn(move || consume(handle));
    }
}
fn fan_out(pool: Arc<Pool>) {
    for _ in 0..4 {
        let pool = pool.clone();
        std::thread::spawn(move || use_handle(pool));
    }
}
fn tasks(pool: Arc<Pool>, names: Vec<String>) {
    for index in 0..4 {
        let handle = pool.clone();
        tokio::spawn(async move { use_handle(handle).await });
        let unused = pool.clone();
        tokio::spawn(async move { consume(index).await });
        let hidden = pool.clone();
        tokio::spawn(async move { let hidden = index; consume(hidden).await });
        let borrowed = pool.clone();
        run(async { use_handle(borrowed).await });
        let copy = names.clone();
        tokio::spawn(async move { consume(copy).await });
    }
}
use std::sync::Arc;`,
  });
  const result = await checkPolyglot([directory]);
  assert.deepEqual(
    result.findings.filter(({ ruleId }) => ruleId === 'rust-clone-in-loop').map(({ line }) => line),
    [5, 7, 10, 14, 21, 35, 37, 39, 41],
  );
});

test(
  'rust-clone-in-loop checks destructured bindings before cloning and before moving',
  nativeOnly,
  async (context) => {
    const task = (body: string) => `fn tasks(sender: std::sync::Arc<Pool>) { ${body} }`;
    const clone = 'let handle = sender.clone();';
    const capture = 'run(move || consume(handle));';
    const fanOut = `for _ in 0..4 { ${clone} ${capture} }`;
    const directory = fixture(context, {
      'tuple.rs': task(`let (sender, _) = pair; ${fanOut}`),
      'struct.rs': task(`let Item { sender, .. } = item; ${fanOut}`),
      'loop.rs': task(`for (sender, _) in pairs { ${clone} ${capture} }`),
      'if.rs': task(`if let Some(sender) = item { ${fanOut} }`),
      'while.rs': task(`while let Some(sender) = items.next() { ${clone} ${capture} }`),
      'arm.rs': task(`match item { Some(sender) => { ${fanOut} }, _ => {} }`),
      'closure.rs': task(`run(|(sender, _)| { ${fanOut} });`),
      'rebound.rs': task(`for _ in 0..4 { ${clone} let (handle, _) = pair; ${capture} }`),
      'nested.rs': task(`for _ in 0..4 { ${clone} if let Some(handle) = item { ${capture} } }`),
      'intervening.rs': task(`for _ in 0..4 { ${clone} let (name, _) = pair; ${capture} }`),
      'later.rs': task(`for _ in 0..4 { ${clone} ${capture} let (handle, _) = pair; }`),
      'other.rs': task(`let Item { sender: other } = item; ${fanOut}`),
      'else.rs': task(`if let Some(sender) = item { consume(sender); } else { ${fanOut} }`),
    });
    const result = await checkPolyglot([directory]);
    assert.deepEqual(
      result.findings
        .filter(({ ruleId }) => ruleId === 'rust-clone-in-loop')
        .map(({ file }) => path.basename(file))
        .sort(),
      ['arm.rs', 'closure.rs', 'if.rs', 'loop.rs', 'nested.rs', 'rebound.rs', 'struct.rs', 'tuple.rs', 'while.rs'],
    );
  },
);

test('rust-clone-in-loop distinguishes shadowing patterns from captured values', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'patterns.rs': `fn tasks(pool: std::sync::Arc<Pool>) {
    for index in 0..4 {
        let matched = pool.clone();
        run(move || match Some(index) { Some(matched) => consume(matched), _ => {} });
        let bound = pool.clone();
        run(move || { if let Some(bound) = Some(index) { consume(bound); } });
        let captured = pool.clone();
        run(move || { if let Some(value) = Some(captured) { consume(value); } });
    }
}`,
  });
  const result = await checkPolyglot([directory]);
  assert.deepEqual(
    result.findings.filter(({ ruleId }) => ruleId === 'rust-clone-in-loop').map(({ line }) => line),
    [3, 5],
  );
});

test(
  'rust-clone-in-loop distinguishes library handles from unrelated types of the same name',
  nativeOnly,
  async (context) => {
    const task = (type: string) => `fn tasks(pool: ${type}<Pool>) {
    for _ in 0..4 {
        let handle = pool.clone();
        tokio::spawn(async move { use_handle(handle).await });
    }
}`;
    const directory = fixture(context, {
      'qualified.rs': task('std::sync::Arc'),
      'grouped.rs': 'use std::sync::{Mutex, Arc};\n' + task('Arc'),
      'imported.rs': 'use std::rc::Rc;\n' + task('Rc'),
      'channel.rs': 'use std::sync::mpsc::Sender;\n' + task('Sender'),
      'sync.rs': 'use std::sync::mpsc::SyncSender;\n' + task('SyncSender'),
      'tokio.rs': 'use tokio::sync::mpsc::Sender;\n' + task('Sender'),
      'qualified-unbounded.rs': task('tokio::sync::mpsc::UnboundedSender'),
      'unbounded.rs': 'use tokio::sync::mpsc::UnboundedSender;\n' + task('UnboundedSender'),
      'custom-unbounded.rs': 'use custom::UnboundedSender;\n' + task('UnboundedSender'),
      'aliased.rs': 'use std::sync::Arc as Shared;\n' + task('Shared'),
      'wrong-alias.rs': 'use custom::Arc as Shared;\n' + task('Shared'),
      'different.rs': 'use std::sync::Arc as Shared;\n' + task('Other'),
      'local.rs': 'struct Arc<T>(Vec<T>);\n' + task('Arc'),
      'other.rs': 'use custom::Rc;\n' + task('Rc'),
      'custom.rs': task('custom::Sender'),
      'nested.rs': 'use std::sync::Arc;\nmod inner { struct Arc<T>(Vec<T>);\n' + task('Arc') + '\n}',
    });
    const result = await checkPolyglot([directory]);
    assert.deepEqual(
      result.findings
        .filter(({ ruleId }) => ruleId === 'rust-clone-in-loop')
        .map(({ file }) => path.basename(file))
        .sort(),
      ['custom-unbounded.rs', 'custom.rs', 'different.rs', 'local.rs', 'nested.rs', 'other.rs', 'wrong-alias.rs'],
    );
  },
);
