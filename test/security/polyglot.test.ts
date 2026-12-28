import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { checkSecurityPolyglot } from '../../lib/security/polyglot.js';
import { runSecurityPolyglot } from '../../lib/security/polyglot-command.js';
import { specializedUsage } from '../../lib/shared/usage/security.js';
import type { FileMap } from '../types/project-files.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

function fixture(context: TestContext, files: FileMap): string {
  return optedInProject(context, files, { isolate: false, prefix: 'loadwise sec polyglot ' });
}

const securityRuleRoot = packagePath('polyglot/security');

test('C# file-scoped namespaces keep Process and BinaryFormatter imports visible', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'Service.cs': `namespace Demo;
using Microsoft.AspNetCore.Http;
using System.Diagnostics;
using System.Runtime.Serialization.Formatters.Binary;
class Service {
  object Read(HttpRequest request, string name) {
    Process.Start(name);
    var formatter = new BinaryFormatter();
    return formatter.Deserialize(request.Body);
  }
}
`,
  });
  const report = await checkSecurityPolyglot([directory]);
  assert.deepEqual(
    report.findings.map(({ ruleId }) => ruleId),
    ['csharp-process-start', 'csharp-binaryformatter-request-deserialization'],
  );
});

test('Python SQLite review recognizes imported and context-managed connections', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'store.py': `import sqlite3
from sqlite3 import connect
def direct(name):
    db = connect(":memory:")
    db.execute(f"SELECT id FROM users WHERE name = {name}")
def scoped(name):
    with sqlite3.connect(":memory:") as db:
        db.execute(f"SELECT id FROM users WHERE name = {name}")
        db.execute("SELECT id FROM users WHERE name = ?", (name,))
def scoped_cursor(name):
    with connect(":memory:") as db:
        cursor = db.cursor()
        cursor.execute(f"SELECT id FROM users WHERE name = {name}")
def shadowed(connect, name):
    db = connect(":memory:")
    db.execute(f"SELECT id FROM users WHERE name = {name}")
def replaced(name, preview):
    with sqlite3.connect(":memory:") as db:
        db = preview
        db.execute(f"SELECT id FROM users WHERE name = {name}")
def unrelated(name, preview):
    with preview.connect() as db:
        db.execute(f"SELECT id FROM users WHERE name = {name}")
`,
    'direct.py': `from sqlite3 import connect
def direct(name):
    with connect(":memory:") as db:
        db.execute(f"SELECT id FROM users WHERE name = {name}")
`,
  });
  const report = await checkSecurityPolyglot([directory]);
  assert.deepEqual(
    report.findings
      .filter(({ ruleId }) => ruleId === 'python-sqlite-unbound-value')
      .map(({ file, line }) => [path.basename(file), line]),
    [
      ['direct.py', 4],
      ['store.py', 5],
      ['store.py', 8],
      ['store.py', 13],
    ],
  );
});

test('polyglot checks bind options, SQL text and client constructors to their API', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'process.py': `import subprocess
subprocess.run(build_cmd(shell=True), shell=False)
subprocess.run(build_cmd(shell=False), shell=True)
`,
    'query.cs': `class Query {
  void Read(string name, int id) {
    Orders.FromSqlRaw($"select {name} where id = {{0}}", id);
    ctx.Database.ExecuteSqlRaw($"delete from {name} where id = {{0}}", id);
    Orders.FromSqlRaw("select {0}", $"prefix-{name}");
    Orders.FromSqlRaw(($"select {name}"));
    Orders.FromSqlRaw($"select 1");
    Orders.FromSqlRaw($"select {{0}}", id);
    ForTenant($"{name}").FromSqlRaw("select 1");
  }
}
`,
    'request.rs': `fn request() {
    reqwest::Client::builder().danger_accept_invalid_certs(true);
    reqwest::ClientBuilder::new().danger_accept_invalid_certs(true);
    Client::builder().danger_accept_invalid_certs(true);
    unrelated(reqwest::Client::builder()).danger_accept_invalid_certs(true);
    reqwest::blocking::Client::builder().danger_accept_invalid_certs(true);
    reqwest::blocking::ClientBuilder::new().danger_accept_invalid_certs(true);
    reqwest::blocking::Client::builder().danger_accept_invalid_certs(false);
}
`,
  });
  const scan = await checkSecurityPolyglot([directory]);
  assert.deepEqual(
    scan.findings.map((finding) => `${path.basename(finding.file)}:${finding.line}:${finding.ruleId}`).sort(),
    [
      'process.py:3:python-subprocess-shell-true',
      'query.cs:3:csharp-ef-from-sql-raw',
      'query.cs:4:csharp-ef-from-sql-raw',
      'query.cs:6:csharp-ef-from-sql-raw',
      'request.rs:2:rust-reqwest-danger-accept-invalid-certs',
      'request.rs:3:rust-reqwest-danger-accept-invalid-certs',
      'request.rs:6:rust-reqwest-danger-accept-invalid-certs',
      'request.rs:7:rust-reqwest-danger-accept-invalid-certs',
    ],
  );
});

const expectedRulesByLanguage: Record<string, readonly string[]> = {
  'python.yml': [
    'python-insecure-deserialization',
    'python-unsafe-yaml-load',
    'python-subprocess-shell-true',
    'python-requests-tls-verify-disabled',
  ],
  'go.yml': ['go-exec-command-shell', 'go-sql-sprintf-injection', 'go-tls-insecure-skip-verify'],
  'java.yml': ['java-runtime-exec', 'java-sql-string-concat'],
  'csharp.yml': ['csharp-process-start', 'csharp-ef-from-sql-raw'],
  'rust.yml': ['rust-command-shell', 'rust-unsafe-raw-pointer-deref', 'rust-reqwest-danger-accept-invalid-certs'],
};

test('security polyglot sgconfig.yml and rule YAML files exist with expected rule IDs', () => {
  const sgconfig = fs.readFileSync(path.join(securityRuleRoot, 'sgconfig.yml'), 'utf8');
  assert.match(sgconfig, /ruleDirs:\s*\n\s*-\s*rules/);
  for (const [file, ruleIds] of Object.entries(expectedRulesByLanguage)) {
    const content = fs.readFileSync(path.join(securityRuleRoot, 'rules', file), 'utf8');
    for (const id of ruleIds) {
      assert.ok(content.includes(`id: ${id}`), `Expected ${id} in ${file}`);
    }
  }
});

test('loadwise sec polyglot validates arguments and prints usage on --help', async () => {
  assert.match(specializedUsage('polyglot'), /loadwise sec polyglot/);
  const code = await runSecurityPolyglot(['--help']);
  assert.equal(code, 0);
  await assert.rejects(runSecurityPolyglot([]), /Pass at least one/);
});

test('security polyglot scans Python, Go, Java, C# and Rust security patterns', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'app.py': `import pickle, yaml, subprocess, os
data = pickle.loads(raw)
cfg = yaml.load(doc)
safe_cfg = yaml.load(doc, Loader=yaml.SafeLoader)
subprocess.run(cmd, shell=True)
subprocess.run(["ls", "-la"], shell=False)
`,
    'cmd.go': `package demo
import (
  "database/sql"
  "fmt"
  "os/exec"
)
func run(db *sql.DB, user string) {
  exec.Command("sh", "-c", user)
  exec.Command("ls", "-la")
  db.Query(fmt.Sprintf("SELECT * FROM users WHERE name = '%s'", user))
  db.Query("SELECT * FROM users WHERE name = $1", user)
}
`,
    'Exec.java': `import java.sql.Statement;
class Exec {
  void run(Statement stmt, String user) throws Exception {
    Runtime.getRuntime().exec(user);
    stmt.executeQuery("SELECT * FROM users WHERE name = '" + user + "'");
    stmt.executeQuery("SELECT * FROM users");
  }
}
`,
    'Proc.cs': `using System.Diagnostics;
class Proc {
  void Run(string arg, dynamic ctx, string name) {
    Process.Start(arg);
    ctx.Users.FromSqlRaw($"SELECT * FROM Users WHERE Name = {name}");
    ctx.Users.FromSqlRaw("SELECT * FROM Users");
  }
}
`,
    'unsafe_ops.rs': `use std::process::Command;
fn run(ptr: *const i32) -> i32 {
  let _ = Command::new("sh");
  let _ = Command::new("ls");
  unsafe { *ptr }
}
`,
  });

  const result = await checkSecurityPolyglot([directory]);
  assert.equal(result.scannedFiles, 5);
  const foundIds = result.findings.map((finding) => finding.ruleId).sort();
  assert.deepEqual(foundIds, [
    'csharp-ef-from-sql-raw',
    'csharp-process-start',
    'go-exec-command-shell',
    'go-sql-sprintf-injection',
    'java-runtime-exec',
    'java-sql-string-concat',
    'python-insecure-deserialization',
    'python-subprocess-shell-true',
    'python-unsafe-yaml-load',
    'rust-command-shell',
    'rust-unsafe-raw-pointer-deref',
  ]);
});

// A chain that mixes two different constants is still reported: the YAML util binds one constant per match.
test(
  'Java and C# SQL concatenation rules skip literal and single same-file constant chains',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Report.java': `class Report {
  private static final String TABLE = "orders";
  private static final String COLUMNS = "id";
  private static String mutable = "orders";
  void run(java.sql.Statement statement, String name) throws Exception {
    statement.executeQuery("SELECT id, total " + "FROM orders WHERE total > 100");
    statement.executeQuery("SELECT id FROM " + TABLE);
    statement.executeQuery("SELECT id FROM orders WHERE name = '" + name + "'");
    statement.executeQuery("SELECT id FROM " + mutable);
    statement.executeQuery("SELECT " + COLUMNS + " FROM " + TABLE);
    statement.executeQuery("SELECT " + TABLE + name);
  }
  void shadow(java.sql.Statement statement, String TABLE) throws Exception {
    statement.executeQuery("SELECT " + TABLE);
  }
  void pattern(java.sql.Statement statement, Object input) throws Exception {
    if (input instanceof String TABLE) statement.executeQuery("SELECT " + TABLE);
    switch (input) {
      case String TABLE -> statement.executeQuery("SELECT " + TABLE);
      default -> {}
    }
  }
  void use(java.sql.Statement statement) throws Exception {
    String target = TABLE;
    statement.executeQuery("SELECT * FROM " + TABLE);
  }
}
`,
      'Report.cs': `class Report {
  private const string Table = "Orders";
  private const string Columns = "Id";
  void Run(string name) {
    Orders.FromSqlRaw("SELECT * FROM Orders " + @"WHERE Total > 100");
    Orders.FromSqlRaw("SELECT * FROM " + Table);
    Orders.FromSqlRaw("SELECT * FROM Orders WHERE Name = '" + name + "'");
    Orders.FromSqlRaw("SELECT " + Columns + " FROM " + Table);
    Orders.FromSqlRaw("SELECT " + name, "tag:" + Table);
  }
  void Shadow(string Table) {
    Orders.FromSqlRaw("SELECT " + Table);
  }
  void Lookup() {
    if (TryRead(out var Table)) Orders.FromSqlRaw("SELECT " + Table);
  }
  void Lambda(IEnumerable<string> tables) {
    var rows = tables.Select(Table => Orders.FromSqlRaw("SELECT " + Table));
    var fixedRows = tables.Select(item => Orders.FromSqlRaw("SELECT " + Table));
  }
  void Query(IEnumerable<string> tables) {
    var rows = from Table in tables select Orders.FromSqlRaw("SELECT " + Table);
    var derived = from row in tables let Table = row select Orders.FromSqlRaw("SELECT " + Table);
    var joined = from row in tables join Table in tables on row equals Table select Orders.FromSqlRaw("SELECT " + Table);
    var typed = from row in tables join string Table in tables on row equals Table select Orders.FromSqlRaw("SELECT " + Table);
    var grouped = from row in tables join item in tables on row equals item into Table select Orders.FromSqlRaw("SELECT " + Table);
    var continued = from row in tables select row into Table select Orders.FromSqlRaw("SELECT " + Table);
    var fixedRows = from row in tables let alias = Table select Orders.FromSqlRaw("SELECT " + Table);
    var fixedJoin = from row in tables join item in tables on Table equals item select Orders.FromSqlRaw("SELECT " + Table);
  }
  void Tuple() {
    var (Table, count) = Read();
    Orders.FromSqlRaw("SELECT " + Table);
  }
  void Use() {
    string target = Table;
    Orders.FromSqlRaw("SELECT " + Table);
  }
}
`,
    });
    const result = await checkSecurityPolyglot([directory]);
    const found = result.findings.map((finding) => `${path.basename(finding.file)}:${finding.line}:${finding.ruleId}`);
    assert.deepEqual(found.sort(), [
      'Report.cs:12:csharp-ef-from-sql-raw',
      'Report.cs:15:csharp-ef-from-sql-raw',
      'Report.cs:18:csharp-ef-from-sql-raw',
      'Report.cs:22:csharp-ef-from-sql-raw',
      'Report.cs:23:csharp-ef-from-sql-raw',
      'Report.cs:24:csharp-ef-from-sql-raw',
      'Report.cs:25:csharp-ef-from-sql-raw',
      'Report.cs:26:csharp-ef-from-sql-raw',
      'Report.cs:27:csharp-ef-from-sql-raw',
      'Report.cs:33:csharp-ef-from-sql-raw',
      'Report.cs:7:csharp-ef-from-sql-raw',
      'Report.cs:8:csharp-ef-from-sql-raw',
      'Report.cs:9:csharp-ef-from-sql-raw',
      'Report.java:10:java-sql-string-concat',
      'Report.java:11:java-sql-string-concat',
      'Report.java:14:java-sql-string-concat',
      'Report.java:17:java-sql-string-concat',
      'Report.java:19:java-sql-string-concat',
      'Report.java:8:java-sql-string-concat',
      'Report.java:9:java-sql-string-concat',
    ]);
  },
);

test(
  'SQL rules check the whole concatenation and accept literal-only field initializers',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Queries.java': `class Queries {
  static final String TABLE = "or" + ("de" + "rs");
  static final String DYNAMIC = "ord" + read();
  static final String BLOCK = """
      orders
      """;
  void run(java.sql.Statement statement, String name) throws Exception {
    statement.executeQuery("SELECT " + "id" + name);
    statement.executeQuery(("SELECT " + "id") + name);
    statement.executeQuery("SELECT * FROM " + TABLE);
    statement.executeQuery("SELECT * FROM " + DYNAMIC);
    statement.executeQuery("SELECT * FROM " + BLOCK);
    statement.executeQuery("""
        SELECT id
        """ + " FROM orders");
    statement.executeQuery("SELECT * FROM " + TABLE + name);
    statement.execute("INSERT INTO " + name, new String[] { "i" + "d" });
    statement.executeUpdate("UPDATE " + name, new String[] { "i" + "d" });
    statement.execute("INSERT INTO " + name, java.sql.Statement.RETURN_GENERATED_KEYS);
    statement.executeUpdate("UPDATE " + TABLE, new String[] { "i" + "d" });
  }
}`,
      'Queries.cs': `class Queries {
  const string Table = "Or" + (@"de" + "rs");
  const string Unknown = "Or" + Settings.Suffix;
  void Run(string name) {
    Orders.FromSqlRaw("SELECT " + "id" + name);
    Orders.FromSqlRaw(("SELECT " + "id") + name);
    Orders.FromSqlRaw("SELECT * FROM " + Table);
    Orders.FromSqlRaw("SELECT * FROM " + Unknown);
    Orders.FromSqlRaw("SELECT * FROM " + Table + name);
  }
}`,
    });
    const result = await checkSecurityPolyglot([directory]);
    const lines = (ruleId: string) =>
      result.findings.filter((finding) => finding.ruleId === ruleId).map((finding) => finding.line);
    assert.deepEqual(lines('java-sql-string-concat'), [8, 9, 11, 16, 17, 18, 19]);
    assert.deepEqual(lines('csharp-ef-from-sql-raw'), [5, 6, 8, 9]);
  },
);

test('Python YAML rule requires a provably safe loader in the loader argument', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'loaders.py': [
      'import yaml',
      'from yaml import BaseLoader, SafeLoader, CSafeLoader as AcceleratedSafeLoader',
      'yaml.load(doc, yaml.SafeLoader)',
      'yaml.load(doc, Loader=yaml.BaseLoader)',
      'yaml.load(doc, CSafeLoaderShadow)',
      'yaml.load(doc, Loader=BaseLoader)',
      'yaml.load(doc, AcceleratedSafeLoader)',
      'yaml.load(doc, Loader=DynamicSafeLoader)',
      'yaml.load(doc, Loader=unknown.SafeLoader)',
      'yaml.load(yaml.SafeLoader, yaml.FullLoader)',
      'def other_loader(SafeLoader):',
      '    return yaml.load(doc, SafeLoader)',
      'def other_module(yaml):',
      '    return yaml.load(doc, yaml.SafeLoader)',
      'import yaml as yaml_api',
      'yaml.load(doc, Loader=yaml_api.CBaseLoader)',
      'def reassigned_loader(loader):',
      '    BaseLoader = loader',
      '    return yaml.load(doc, BaseLoader)',
    ].join('\n'),
  });
  const result = await checkSecurityPolyglot([directory]);
  assert.deepEqual(
    result.findings.filter(({ ruleId }) => ruleId === 'python-unsafe-yaml-load').map(({ line }) => line),
    [5, 8, 9, 10, 12, 14, 19],
  );
});

test('Python YAML loader evidence follows the exact attribute and binding scope', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'attributes.py': [
      'import yaml',
      'yaml.Dumper = yaml.SafeDumper',
      'yaml.BaseLoader = alternate',
      'yaml.load("a: 1", Loader=yaml.SafeLoader)',
      'yaml.load("a: 1", Loader=yaml.BaseLoader)',
    ].join('\n'),
    'replaced.py': ['import yaml', 'yaml.SafeLoader = alternate', 'yaml.load("a: 1", Loader=yaml.SafeLoader)'].join(
      '\n',
    ),
    'parameters.py': [
      'import yaml',
      'def read(doc=yaml.safe_dump({}), schema: yaml.SafeLoader = None):',
      '    return yaml.load(doc, Loader=yaml.SafeLoader)',
      'def local_module(yaml: object, doc):',
      '    return yaml.load(doc, Loader=yaml.SafeLoader)',
      'def initialized_default(yaml=yaml.load("a: 1", Loader=yaml.SafeLoader)):',
      '    return yaml.load("a: 1", Loader=yaml.SafeLoader)',
      'def reassigned_default(value=yaml.load("a: 1", Loader=yaml.SafeLoader)):',
      '    yaml = alternate',
      '    return yaml.load("a: 1", Loader=yaml.SafeLoader)',
      'def enclosing_parameter(yaml):',
      '    def inner(value=yaml.load("a: 1", Loader=yaml.SafeLoader)):',
      '        return value',
      '    return inner',
    ].join('\n'),
    'classes.py': [
      'import yaml',
      'class Options:',
      '    yaml = alternate',
      '    data = yaml.load("a: 1", Loader=yaml.SafeLoader)',
      '    def parse(self, doc):',
      '        return yaml.load(doc, Loader=yaml.SafeLoader)',
      'yaml.load("a: 1", Loader=yaml.SafeLoader)',
    ].join('\n'),
    'nested.py': [
      'def local_import(yaml):',
      '    def parse(doc):',
      '        import yaml',
      '        import os',
      '        import formatter.yaml',
      '        from pathlib import Path',
      '        note = "settings"',
      '        return yaml.load(doc, Loader=yaml.SafeLoader)',
      '    return parse',
      'def enclosing_parameter(yaml):',
      '    def parse(doc):',
      '        return yaml.load(doc, Loader=yaml.SafeLoader)',
      '    return parse',
      'def replaced_attribute(yaml):',
      '    def parse(doc):',
      '        import yaml',
      '        yaml.SafeLoader = alternate',
      '        return yaml.load(doc, Loader=yaml.SafeLoader)',
      '    return parse',
      'def replaced_module(yaml):',
      '    def parse(doc):',
      '        import yaml',
      '        import formatter as yaml',
      '        return yaml.load(doc, Loader=yaml.SafeLoader)',
      '    return parse',
      'def lambda_parameter(yaml):',
      '    def parse(doc):',
      '        import yaml',
      '        return (lambda yaml: yaml.load(doc, Loader=yaml.SafeLoader))(alternate)',
      '    return parse',
    ].join('\n'),
    'from-import.py': [
      'def outer(yaml):',
      '    def parse(doc):',
      '        import yaml',
      '        from formatter import yaml',
      '        return yaml.load(doc, Loader=yaml.SafeLoader)',
      '    return parse',
    ].join('\n'),
    'submodule.py': [
      'def outer(yaml):',
      '    def parse(doc):',
      '        import yaml',
      '        import yaml.tokens',
      '        return yaml.load(doc, Loader=yaml.SafeLoader)',
      '    return parse',
      'def alias_submodule(yaml):',
      '    def parse(doc):',
      '        import yaml',
      '        import yaml.tokens as yaml',
      '        return yaml.load(doc, Loader=yaml.SafeLoader)',
      '    return parse',
    ].join('\n'),
  });
  const result = await checkSecurityPolyglot([directory]);
  assert.deepEqual(
    result.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
    [
      ['attributes.py', 5, 'python-unsafe-yaml-load'],
      ['classes.py', 4, 'python-unsafe-yaml-load'],
      ['from-import.py', 5, 'python-unsafe-yaml-load'],
      ['nested.py', 12, 'python-unsafe-yaml-load'],
      ['nested.py', 18, 'python-unsafe-yaml-load'],
      ['nested.py', 24, 'python-unsafe-yaml-load'],
      ['nested.py', 29, 'python-unsafe-yaml-load'],
      ['parameters.py', 5, 'python-unsafe-yaml-load'],
      ['parameters.py', 7, 'python-unsafe-yaml-load'],
      ['parameters.py', 10, 'python-unsafe-yaml-load'],
      ['parameters.py', 12, 'python-unsafe-yaml-load'],
      ['replaced.py', 3, 'python-unsafe-yaml-load'],
      ['submodule.py', 11, 'python-unsafe-yaml-load'],
    ],
  );
});

test('Python YAML safe loader evidence uses the latest import of its local name', nativeOnly, async (context) => {
  const directory = fixture(context, {
    'direct-order.py': [
      'import yaml',
      'from formats import Loader as Reader',
      'from yaml import SafeLoader as Reader',
      'from pathlib import Path',
      'yaml.load("title: Preview", Reader)',
      'from formats import Loader as Reader',
      'yaml.load("title: Preview", Reader)',
      'from yaml import BaseLoader as Reader',
      'from pathlib import PurePath',
      'yaml.load("title: Preview", Reader)',
    ].join('\n'),
    'module-order.py': [
      'def outer(yaml):',
      '    def parse(doc):',
      '        import json as yaml',
      '        import yaml',
      '        from pathlib import Path',
      '        yaml.load(doc, yaml.SafeLoader)',
      '        import json as yaml',
      '        yaml.load(doc, yaml.SafeLoader)',
      '        import yaml.tokens',
      '        yaml.load(doc, yaml.SafeLoader)',
      '    return parse',
    ].join('\n'),
  });
  const result = await checkSecurityPolyglot([directory]);
  assert.deepEqual(
    result.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
    [
      ['direct-order.py', 7, 'python-unsafe-yaml-load'],
      ['module-order.py', 8, 'python-unsafe-yaml-load'],
    ],
  );
});

test(
  'regression: Python YAML rule accepts try/except imports and yaml.loader safe loaders',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'fallback.py': [
        'import yaml',
        'try:',
        '    from yaml import CSafeLoader as SafeLoader',
        'except ImportError:',
        '    from yaml import SafeLoader',
        'def read(stream):',
        '    return yaml.load(stream, Loader=SafeLoader)',
      ].join('\n'),
      'submodule.py': [
        'import yaml',
        'import yaml.loader',
        'from yaml.loader import SafeLoader',
        'def read(stream):',
        '    return yaml.load(stream, Loader=yaml.loader.SafeLoader)',
        'def read_imported(stream):',
        '    return yaml.load(stream, Loader=SafeLoader)',
      ].join('\n'),
      'optional.py': [
        'try:',
        '    import yaml',
        'except ImportError:',
        '    yaml = None',
        'def read(stream):',
        '    return yaml.load(stream, Loader=yaml.SafeLoader)',
      ].join('\n'),
      'unsafe.py': [
        'import yaml',
        'try:',
        '    from yaml import CLoader as Loader',
        'except ImportError:',
        '    from yaml import Loader',
        'def read(stream):',
        '    return yaml.load(stream, Loader=Loader)',
        'try:',
        '    from yaml import CSafeLoader as Mixed',
        'except ImportError:',
        '    from yaml import Loader as Mixed',
        'def read_mixed(stream):',
        '    return yaml.load(stream, Loader=Mixed)',
        'try:',
        '    import yaml',
        'except ImportError:',
        '    import json as yaml',
        'def read_replaced(stream):',
        '    return yaml.load(stream, Loader=yaml.SafeLoader)',
        'try:',
        '    from yaml import SafeLoader as Fallback',
        'except ImportError:',
        '    Fallback = alternate',
        'def read_assigned(stream):',
        '    return yaml.load(stream, Loader=Fallback)',
        'def read_full(stream):',
        '    return yaml.load(stream, Loader=yaml.loader.FullLoader)',
        'def read_other(stream):',
        '    return yaml.load(stream, Loader=other.loader.SafeLoader)',
      ].join('\n'),
    });
    const result = await checkSecurityPolyglot([directory]);
    assert.deepEqual(
      result.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
      [
        ['unsafe.py', 7, 'python-unsafe-yaml-load'],
        ['unsafe.py', 13, 'python-unsafe-yaml-load'],
        ['unsafe.py', 19, 'python-unsafe-yaml-load'],
        ['unsafe.py', 25, 'python-unsafe-yaml-load'],
        ['unsafe.py', 27, 'python-unsafe-yaml-load'],
        ['unsafe.py', 29, 'python-unsafe-yaml-load'],
      ],
    );
  },
);

test(
  'regression: Python rules catch unsafe yaml multi-document loaders and allow safe variants',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'loaders.py': [
        'import yaml',
        'yaml.load_all(stream)',
        'yaml.unsafe_load_all(stream)',
        'yaml.load_all(stream, Loader=yaml.FullLoader)',
        'yaml.safe_load_all(stream)',
        'yaml.load_all(stream, Loader=yaml.SafeLoader)',
        'yaml.load_all(stream, yaml.SafeLoader)',
        'yaml.load_all(stream, yaml.Loader)',
        'yaml.load_all(stream, yaml.CSafeLoader)',
        'from yaml import CSafeLoader, Loader',
        'yaml.load_all(stream, CSafeLoader)',
        'yaml.load_all(stream, Loader)',
        'yaml.load(stream, yaml.CSafeLoader if use_safe else yaml.UnsafeLoader)',
        'yaml.load_all(stream, (yaml.SafeLoader))',
        'yaml.load_all(stream, (yaml.Loader))',
      ].join('\n'),
    });
    const result = await checkSecurityPolyglot([directory]);
    assert.deepEqual(
      result.findings.map(({ line, ruleId }) => [line, ruleId]),
      [
        [2, 'python-unsafe-yaml-load'],
        [3, 'python-unsafe-yaml-load'],
        [4, 'python-unsafe-yaml-load'],
        [8, 'python-unsafe-yaml-load'],
        [12, 'python-unsafe-yaml-load'],
        [13, 'python-unsafe-yaml-load'],
        [15, 'python-unsafe-yaml-load'],
      ],
    );
  },
);

test(
  'CSharp Process.Start rule distinguishes literal direct argv from shell or unknown execution',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'Commands.cs': `using System.Diagnostics;
class Commands {
  void Check(string input) {
    Process.Start(new ProcessStartInfo("report-tool") { UseShellExecute = false, ArgumentList = { "status" } });
    System.Diagnostics.Process.Start(new System.Diagnostics.ProcessStartInfo("report-tool") { ArgumentList = { "status", "summary" }, UseShellExecute = false });
    Process.Start(new ProcessStartInfo("cmd.exe") { UseShellExecute = false, ArgumentList = { "/c", "status" } });
    Process.Start(new ProcessStartInfo(input) { UseShellExecute = false, ArgumentList = { "status" } });
    Process.Start(new ProcessStartInfo("report-tool") { UseShellExecute = false, ArgumentList = { input } });
    Process.Start(new ProcessStartInfo("report-tool") { UseShellExecute = true, ArgumentList = { "status" } });
    Process.Start(new ProcessStartInfo("report-tool") { UseShellExecute = false, ArgumentList = { "status" }, FileName = input });
  }
}
`,
      'Local.cs': `using System.Diagnostics;
class Process {
  public static void Start(string message) { }
  void Print() { Process.Start("status"); }
}
`,
      'GlobalUsings.cs': 'global using System.Diagnostics;',
      'GlobalCommands.cs': `class GlobalCommands {
  void Check() { Process.Start("report-tool"); }
}
`,
      'GenericCommands.cs': `using System.Diagnostics;
class Process<T> { }
class GenericCommands {
  void Check() { Process.Start("report-tool"); }
}
`,
      'ScopedCommands.cs': `namespace Framework {
  using System.Diagnostics;
  class ScopedCommands {
    void Check() { Process.Start("report-tool"); }
  }
}
namespace Local {
  class Process {
    public static void Start(string message) { }
  }
  class LocalCommands {
    void Print() { Process.Start("status"); }
  }
}
`,
      'NestedCommands.cs': `namespace Outer {
  class Process { }
  namespace Inner {
    using Process = System.Diagnostics.Process;
    class Commands {
      void Check() { Process.Start("report-tool"); }
    }
  }
}
`,
    });
    const result = await checkSecurityPolyglot([directory]);
    const locations = result.findings
      .filter(({ ruleId }) => ruleId === 'csharp-process-start')
      .map(({ file, line }) => `${path.basename(file)}:${line}`);
    assert.deepEqual(locations, [
      'Commands.cs:6',
      'Commands.cs:7',
      'Commands.cs:8',
      'Commands.cs:9',
      'Commands.cs:10',
      'GenericCommands.cs:4',
      'GlobalCommands.cs:2',
      'NestedCommands.cs:6',
      'ScopedCommands.cs:4',
    ]);
  },
);

test('loadwise sec polyglot CLI dispatches and outputs JSON findings', nativeOnly, (context) => {
  const directory = fixture(context, {
    'vuln.py': `import pickle
pickle.loads(payload)
`,
  });
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const child = spawnSync(process.execPath, [bin, 'sec', 'polyglot', directory, '--json'], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.equal(child.status, 1);
  const parsed = JSON.parse(child.stdout);
  assert.equal(parsed.scannedFiles, 1);
  assert.equal(parsed.findings.length, 1);
  assert.equal(parsed.findings[0].ruleId, 'python-insecure-deserialization');
});

test(
  'security polyglot flags explicit HTTPS peer verification opt-outs only on identified production clients',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'client.py': `import requests
requests.get("https://example.com", verify=False)
requests.post("https://example.com", verify=True)
requests.get("https://example.com", verify="/etc/ssl/ca.pem")
requests.get("https://example.com", params=dict(verify=False), verify=True)
custom_client.get("https://example.com", verify=False)
`,
      'aliases.py': `import requests as http
http.get(url, verify=False)
def run(http: Client):
  http.get(url, verify=False)
def iterator():
  for http in clients:
    http.get(url, verify=False)
def resource():
  with open_client() as http:
    http.get(url, verify=False)
def annotated():
  http: Client = custom()
  http.get(url, verify=False)
def local():
  import requests as local_http
  local_http.post(url, verify=False)
`,
      'other.py': `import my_pkg.requests
import fake as requests
requests.get(url, verify=False)
`,
      'shadowed_requests.py': `def run(requests):
  requests.get("https://example.com", verify=False)
def local_obj():
  requests = make_client()
  requests.get("https://example.com", verify=False)
`,
      'test_client.py': `import requests
requests.get("https://example.com", verify=False)
`,
      'client.go': `package client
import "crypto/tls"
func bad() *tls.Config {
  return &tls.Config{InsecureSkipVerify: true}
}
func customVerifier() *tls.Config {
  return &tls.Config{InsecureSkipVerify: true, VerifyPeerCertificate: verifyFn}
}
func customConnVerifier() *tls.Config {
  return &tls.Config{InsecureSkipVerify: true, VerifyConnection: verifyConnFn}
}
func postAssignedVerifier() *tls.Config {
  cfg := &tls.Config{InsecureSkipVerify: true}
  cfg.VerifyConnection = verifyConnFn
  return cfg
}
func postDisabled() *tls.Config {
  cfg := &tls.Config{InsecureSkipVerify: true}
  cfg.InsecureSkipVerify = false
  return cfg
}
func safe() *tls.Config {
  return &tls.Config{InsecureSkipVerify: false}
}
func nestedStruct() *tls.Config {
  return &tls.Config{
    InsecureSkipVerify: false,
    GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
      _ = struct{ InsecureSkipVerify bool }{InsecureSkipVerify: true}
      return &tls.Certificate{}, nil
    },
  }
}
func unrelated() MyConfig {
  return MyConfig{InsecureSkipVerify: true}
}
`,
      'unrelated_tls.go': `package client
import tls "example.org/project/settings"
func unrelatedImport() tls.Config {
  return tls.Config{InsecureSkipVerify: true}
}
`,
      'client_test.go': `package client
import "crypto/tls"
func testOnly() *tls.Config {
  return &tls.Config{InsecureSkipVerify: true}
}
`,
      'client.rs': `use reqwest::Client;
fn bad() {
  let _ = Client::builder().danger_accept_invalid_certs(true).build();
}
fn safe() {
  let _ = Client::builder().danger_accept_invalid_certs(false).build();
}
fn unrelated_same_file(builder: FakeBuilder) {
  let _ = builder.danger_accept_invalid_certs(true);
}
#[test]
#[ignore]
fn test_attr_first() {
  let _ = Client::builder().danger_accept_invalid_certs(true).build();
}
#[ignore]
#[test]
fn test_attr_second() {
  let _ = Client::builder().danger_accept_invalid_certs(true).build();
}
#[tokio::test(flavor = "multi_thread")]
async fn test_tokio_args() {
  let _ = Client::builder().danger_accept_invalid_certs(true).build();
}
#[cfg(test)]
fn test_cfg_fn() {
  let _ = Client::builder().danger_accept_invalid_certs(true).build();
}
#[cfg(test)]
#[allow(dead_code)]
mod tests {
  use reqwest::Client;
  fn test_only() {
    let _ = Client::builder().danger_accept_invalid_certs(true).build();
  }
}
fn prod_after_test() {
  let _ = Client::builder().danger_accept_invalid_certs(true).build();
}
#[test]
// explains the test
fn test_comment_between() {
  let _ = Client::builder().danger_accept_invalid_certs(true).build();
}
`,
      'inner_cfg.rs': `#![cfg(test)]
use reqwest::Client;
fn fixture() {
  let _ = Client::builder().danger_accept_invalid_certs(true).build();
}
`,
    });

    const result = await checkSecurityPolyglot([directory]);
    const findings = result.findings
      .map((finding) => `${path.basename(finding.file)}:${finding.line}:${finding.column}:${finding.ruleId}`)
      .sort();
    assert.deepEqual(findings, [
      'aliases.py:16:3:python-requests-tls-verify-disabled',
      'aliases.py:2:1:python-requests-tls-verify-disabled',
      'client.go:4:11:go-tls-insecure-skip-verify',
      'client.py:2:1:python-requests-tls-verify-disabled',
      'client.rs:38:11:rust-reqwest-danger-accept-invalid-certs',
      'client.rs:3:11:rust-reqwest-danger-accept-invalid-certs',
    ]);
  },
);

test(
  'Python SQLite review identifies a composed value position and keeps bound parameters quiet',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'catalog.py': `import sqlite3
def catalogue(category_id, field):
    connection = sqlite3.connect(":memory:")
    cursor = connection.cursor()
    cursor.execute(f"SELECT id FROM articles WHERE category_id = {category_id}")
    connection.execute(f"SELECT id FROM articles WHERE category_id = {category_id}")
    cursor.execute("SELECT id FROM articles WHERE category_id = ?", (category_id,))
    cursor.execute("SELECT id FROM articles")
    label_column = {"title": "title", "short": "short_title"}[field]
    cursor.execute(f"SELECT {label_column} FROM articles WHERE category_id = ?", (category_id,))
def unrelated(search):
    def prepare_preview():
        search = sqlite3.connect(":memory:")
        return search
    preview_category = 7
    search.execute(f"SELECT id FROM articles WHERE category_id = {preview_category}")
def later_setup(connection):
    preview_category = 7
    connection.execute(f"SELECT id FROM articles WHERE category_id = {preview_category}")
    connection = sqlite3.connect(":memory:")
    return connection
def redirected_preview(preview_client):
    preview_category = 7
    connection = sqlite3.connect(":memory:")
    connection = preview_client
    cursor = connection.cursor()
    cursor.execute(f"SELECT id FROM articles WHERE category_id = {preview_category}")
def replaced_cursor(preview_client):
    preview_category = 7
    connection = sqlite3.connect(":memory:")
    connection = preview_client.cursor()
    connection.execute(f"SELECT id FROM articles WHERE category_id = {preview_category}")
`,
    });
    const result = await checkSecurityPolyglot([directory]);
    const findings = result.findings.filter(({ ruleId }) => ruleId === 'python-sqlite-unbound-value');
    assert.deepEqual(
      findings.map(({ line }) => line),
      [5, 6],
    );
  },
);

test(
  'Python SQLite review requires the imported binding, a stable receiver, and value interpolation',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'labels.py': `import sqlite3
def label_lookup(schema: sqlite3.Connection, label, field):
    connection = sqlite3.connect(":memory:")
    label_column = {"title": "title", "short": "short_title"}[field]
    connection.execute(f"SELECT id FROM labels WHERE payload = '{{}}' ORDER BY {label_column}")
    connection.execute(f"SELECT id FROM labels WHERE payload = {label}")
    connection.execute(f"UPDATE labels SET active = 1 WHERE id = {label}")
def preview_with_parameter(sqlite3: object, label):
    connection = sqlite3.connect()
    connection.execute(f"SELECT id FROM labels WHERE id = {label}")
def preview_with_local(preview, label):
    sqlite3 = preview
    connection = sqlite3.connect()
    connection.execute(f"SELECT id FROM labels WHERE id = {label}")
def preview_loop(preview, label):
    connection = sqlite3.connect(":memory:")
    for connection in [preview]:
        pass
    connection.execute(f"SELECT id FROM labels WHERE id = {label}")
def preview_cursor(preview, label):
    connection = sqlite3.connect(":memory:")
    for connection in [preview]:
        pass
    cursor = connection.cursor()
    cursor.execute(f"SELECT id FROM labels WHERE id = {label}")
def preview_with_connection(manager, label):
    connection = sqlite3.connect(":memory:")
    with manager as connection:
        pass
    connection.execute(f"SELECT id FROM labels WHERE id = {label}")
def preview_with_cursor(manager, label):
    connection = sqlite3.connect(":memory:")
    cursor = connection.cursor()
    with manager as connection:
        pass
    cursor.execute(f"SELECT id FROM labels WHERE id = {label}")
def preview_with_module(manager, label):
    with manager as sqlite3:
        pass
    connection = sqlite3.connect()
    connection.execute(f"SELECT id FROM labels WHERE id = {label}")
def keep_connection(manager, label):
    connection = sqlite3.connect(":memory:")
    with manager as preview:
        pass
    connection.execute(f"SELECT id FROM labels WHERE id = {label}")
`,
    });
    const result = await checkSecurityPolyglot([directory]);
    assert.deepEqual(
      result.findings
        .filter(({ ruleId }) => ruleId === 'python-sqlite-unbound-value')
        .map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
      [
        ['labels.py', 6, 'python-sqlite-unbound-value'],
        ['labels.py', 7, 'python-sqlite-unbound-value'],
        ['labels.py', 46, 'python-sqlite-unbound-value'],
      ],
    );
  },
);

test(
  'Python SQLite review distinguishes direct write values from identifiers and bound values',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'writes.py': `import sqlite3
def record(label, field, table, transform):
    connection = sqlite3.connect(":memory:")
    connection.execute(f"UPDATE catalogue SET label = {label}")
    connection.execute(f"UPDATE catalogue SET label = '{label}' WHERE id = ?", (1,))
    connection.execute(f"UPDATE catalogue SET {field} = ?", (label,))
    connection.execute(f"UPDATE {table} SET label = ?", (label,))
    connection.execute(f"UPDATE catalogue SET label = {transform}(?)", (label,))
    connection.execute("UPDATE catalogue SET label = ?", (label,))
    connection.execute(f"INSERT INTO catalogue (label) VALUES ({label})")
    connection.execute("INSERT INTO catalogue (label) VALUES (?)", (label,))
    connection.execute(f"DELETE FROM catalogue WHERE label = {label}")
    connection.execute(f"UPDATE catalogue SET label = ? -- WHERE label = {label}", (label,))
    connection.execute(f"UPDATE catalogue SET label = ? /* WHERE label = {label} */", (label,))
`,
    });
    const result = await checkSecurityPolyglot([directory]);
    assert.deepEqual(
      result.findings
        .filter(({ ruleId }) => ruleId === 'python-sqlite-unbound-value')
        .map(({ line, ruleId }) => [line, ruleId]),
      [4, 5, 10, 12].map((line) => [line, 'python-sqlite-unbound-value']),
    );
  },
);

test(
  'Python SQLite review requires a function body and distinguishes SELECT values from function names',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'selects.py': `import sqlite3
connection = sqlite3.connect(":memory:")
label = "draft"
connection.execute(f"SELECT id FROM catalogue WHERE label = {label}")

def lookup(mode, label):
    connection = sqlite3.connect(":memory:")
    transform = {"lower": "lower", "upper": "upper"}[mode]
    connection.execute(f"SELECT id FROM catalogue WHERE label = {transform}(?)", (label,))
    connection.execute(f"SELECT id FROM catalogue WHERE label = {label} ORDER BY id")
    field = {"short": "short_label", "full": "label"}[mode]
    connection.execute(f'SELECT id FROM catalogue WHERE label = "{field}"')
    connection.execute(f"SELECT id FROM catalogue WHERE label = '{label}'")
`,
    });
    const result = await checkSecurityPolyglot([directory]);
    assert.deepEqual(
      result.findings
        .filter(({ ruleId }) => ruleId === 'python-sqlite-unbound-value')
        .map(({ line, ruleId }) => [line, ruleId]),
      [10, 13].map((line) => [line, 'python-sqlite-unbound-value']),
    );
  },
);

test(
  'regression: go-sql-sprintf-injection inspects only the SQL text argument across standard and context methods',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'queries.go': `package demo
import (
  "context"
  "database/sql"
  "fmt"
)
func run(ctx context.Context, db *sql.DB, user string) {
  db.Query(fmt.Sprintf("SELECT * FROM users WHERE name = '%s'", user))
  db.Query("SELECT " + fmt.Sprintf("%s", user))
  db.QueryContext(ctx, fmt.Sprintf("SELECT * FROM users WHERE name = '%s'", user), user)
  db.ExecContext(ctx, fmt.Sprintf("DELETE FROM users WHERE name = '%s'", user))
  db.Query("SELECT * FROM users WHERE name = $1", fmt.Sprintf("prefix-%s", user))
  db.QueryContext(ctx, "SELECT * FROM users WHERE name = $1", fmt.Sprintf("prefix-%s", user))
  db.Exec("UPDATE users SET note = $1 WHERE id = $2", fmt.Sprintf("u:%s", user), 1)
}
`,
    });

    const result = await checkSecurityPolyglot([directory]);
    assert.deepEqual(
      result.findings.map((finding) => ({ ruleId: finding.ruleId, line: finding.line })),
      [
        { ruleId: 'go-sql-sprintf-injection', line: 8 },
        { ruleId: 'go-sql-sprintf-injection', line: 9 },
        { ruleId: 'go-sql-sprintf-injection', line: 10 },
        { ruleId: 'go-sql-sprintf-injection', line: 11 },
      ],
    );
  },
);

test(
  'shell command rules recognize qualified executable paths only in shell command mode',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'shell.go': String.raw`package fixture
import ("context"; "os/exec")
func commands(ctx context.Context) {
  _ = exec.Command(/* shell */ "/bin/sh", /* mode */ "-c", "echo ready")
  _ = exec.CommandContext(ctx, "/usr/local/bin/bash", "-c", "echo ready")
  _ = exec.Command("C:\\Windows\\System32\\cmd.exe", "/C", "echo ready")
  _ = exec.CommandContext(ctx, "C:/Tools/pwsh.exe", "-Command", "Write-Output ready")
  _ = exec.Command("/bin/ash", "-c", "echo ready")
  _ = exec.Command("/bin/sh", "--version")
  _ = exec.Command("C:/Tools/notcmd.exe", "/c", "status")
  _ = exec.Command("/bin/bash", "status", "-c")
  _ = exec.Command("C:/Tools/cmd.exe", "-Command", "status")
  _ = exec . Command("/bin/sh", "-c", "echo ready")
  _ = exec . CommandContext(ctx, "/bin/bash", "-c", "echo ready")
  _ = exec.Command("dash", "-ec", "echo ready")
  _ = exec.Command("/usr/bin/zsh", "-lc", "echo ready")
  _ = exec.Command("ash", "-e", "script.sh")
  _ = exec.Command("notdash", "-ec", "echo ready")
}
`,
      'shell.rs': String.raw`use std::process::Command;
fn commands() {
  let _ = Command::new("/bin/sh").arg("-c").arg("echo ready");
  let _ = std::process::Command::new("/usr/bin/bash").args(["-c", "echo ready"]);
  let _ = Command::new("C:\\Windows\\System32\\cmd.exe").args(["/C", "echo ready"]);
  let _ = Command::new("C:/Tools/pwsh.exe").arg("-Command").arg("Write-Output ready");
  let _ = Command::new("/bin/not-sh").arg("-c");
  let _ = Command::new("/bin/sh").arg("--version");
  let _ = Command::new("C:/Tools/notcmd.exe").arg("/c");
  let _ = Command::new("C:/Tools/cmd.exe").arg("-Command");
}
`,
    });
    const result = await checkSecurityPolyglot([directory]);
    const findings = result.findings.map(({ file, line, ruleId }) => `${path.basename(file)}:${line} ${ruleId}`).sort();
    assert.deepEqual(findings, [
      'shell.go:13 go-exec-command-shell',
      'shell.go:14 go-exec-command-shell',
      'shell.go:15 go-exec-command-shell',
      'shell.go:16 go-exec-command-shell',
      'shell.go:4 go-exec-command-shell',
      'shell.go:5 go-exec-command-shell',
      'shell.go:6 go-exec-command-shell',
      'shell.go:7 go-exec-command-shell',
      'shell.go:8 go-exec-command-shell',
      'shell.rs:3 rust-command-shell',
      'shell.rs:4 rust-command-shell',
      'shell.rs:5 rust-command-shell',
      'shell.rs:6 rust-command-shell',
    ]);
  },
);

test(
  'Rust raw pointer rule follows local and parameter binding types across shadowing',
  nativeOnly,
  async (context) => {
    const directory = fixture(context, {
      'dereferences.rs': [
        'fn shared(value: &i32) -> i32 { unsafe { *value } }',
        'fn raw(value: *const i32) -> i32 { unsafe { *value } }',
        'fn local_reference() -> i32 { let value: &i32 = &0; unsafe { *value } }',
        'fn local_pointer(raw: *const i32) -> i32 { let value: *const i32 = raw; unsafe { *value } }',
        'fn shadowed_parameter(value: *const i32) -> i32 { let value = &0; unsafe { *value } }',
        'fn pointer_shadow(value: &i32) -> i32 { let value = value as *const i32; unsafe { *value } }',
        'fn shadowed_pointer(raw: *const i32) -> i32 { let item: *const i32 = raw; { let item = &0; unsafe { *item } } }',
        'fn unresolved() -> i32 { let value = caller_supplied(); unsafe { *value } }',
        'fn shadowed_condition(value: *const i32) -> i32 { if let Some(value) = Some(&0) { unsafe { *value } } else { 0 } }',
        'fn loop_capture(value: *const i32) { for index in 0..1 { let _ = (index, unsafe { *value }); } }',
        'fn loop_shadow(value: *const i32) { for value in [&0] { let _ = unsafe { *value }; } }',
        'fn closure_capture(value: *const i32) { let _ = |index: i32| (index, unsafe { *value }); }',
        'fn closure_shadow(value: *const i32) { let _ = |value: &i32| unsafe { *value }; }',
        'fn condition_capture(value: *const i32) { if let Some(index) = Some(0) { let _ = (index, unsafe { *value }); } }',
        'fn struct_shadow(value: *const i32, wrapper: Wrapper) { let Wrapper { value } = wrapper; let _ = unsafe { *value }; }',
        'fn chain_shadow(value: *const i32) { if let Some(value) = Some(&0) && *value == 0 { let _ = unsafe { *value }; } }',
        'fn chain_capture(value: *const i32) { while let Some(index) = Some(0) && index == 0 { let _ = unsafe { *value }; break; } }',
        'fn chain_else(value: *const i32) { if let Some(value) = Some(&0) && *value == 0 {} else { let _ = unsafe { *value }; } }',
        'fn chain_local_capture(raw: *const i32) { let value: *const i32 = raw; if let Some(index) = Some(0) && index == 0 { let _ = unsafe { *value }; } }',
        'fn chain_local_shadow(raw: *const i32) { let value: *const i32 = raw; while let Some(value) = Some(&0) && *value == 0 { let _ = unsafe { *value }; break; } }',
        'fn chain_rebind(raw: *const i32) { if let Some(value) = Some(&0) && *value == 0 { let value: *const i32 = raw; let _ = unsafe { *value }; } }',
        'fn operand_shadow(value: *const i32) { if let Some(value) = Some(&0) && true && unsafe { *value } == 0 {} }',
        'fn operand_capture(value: *const i32) { if let Some(index) = Some(0) && unsafe { *value } == index {} }',
        'fn operand_before_binding(value: *const i32) { if unsafe { *value } == 0 && let Some(value) = Some(&0) && *value == 0 {} }',
        'fn operand_local_shadow(raw: *const i32) { let value: *const i32 = raw; while let Some(value) = Some(&0) && unsafe { *value } == 0 { break; } }',
      ].join('\n'),
    });
    const result = await checkSecurityPolyglot([directory]);
    assert.deepEqual(
      result.findings.filter(({ ruleId }) => ruleId === 'rust-unsafe-raw-pointer-deref').map(({ line }) => line),
      [2, 4, 6, 10, 12, 14, 17, 18, 19, 21, 23, 24],
    );
  },
);
