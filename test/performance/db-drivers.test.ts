import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { createRequire } from 'node:module';
import {
  DbUsageError,
  resolveConnection,
  loadDriver,
  findProjectRoot,
  connect,
} from '../../lib/performance/db/drivers.js';
import type { MongoDriver, MysqlDriver, PgDriver } from '../../lib/performance/types/db-connection.js';

type MysqlSettings = Parameters<MysqlDriver['createConnection']>[0];

const mysqlParts = { DB_HOST: 'h', DB_PORT: '3306', DB_USER: 'u', DB_PASSWORD: 'p', DB_NAME: 'app' };

function fakeMysql(failure?: unknown) {
  const calls: MysqlSettings[] = [];
  const driver: MysqlDriver = {
    createConnection: async (settings) => {
      calls.push(settings);
      if (failure !== undefined) throw failure;
      return { query: async () => [[], undefined], end: async () => {}, destroy: () => {} };
    },
  };
  return { driver, calls };
}

const sentinelUrl = 'postgresql://sentinel_user:sentinel_password@sentinel-host:5432/shop';

function temporaryProject(t: TestContext, modules: Record<string, string> = {}) {
  const root = tempDirectory(t, 'bpc-db-drivers-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"name":"app"}');
  for (const [name, source] of Object.entries(modules)) {
    const directory = path.join(root, 'node_modules', name);
    fs.mkdirSync(directory, { recursive: true });
    fs.writeFileSync(path.join(directory, 'package.json'), JSON.stringify({ name, main: 'index.js' }));
    fs.writeFileSync(path.join(directory, 'index.js'), source);
  }
  return root;
}

test('takes the connection from DATABASE_URL and derives the engine from the scheme', () => {
  const connection = resolveConnection({ env: { DATABASE_URL: sentinelUrl } });
  assert.equal(connection.engine, 'postgres');
  assert.equal(connection.url, sentinelUrl);
  assert.deepEqual(connection.envVarNames, ['DATABASE_URL']);
  assert.equal(connection.databaseName, 'shop');
  assert.equal(connection.redact(`failed ${sentinelUrl} sentinel_password`), 'failed [redacted] [redacted]');
});

test('a PostgreSQL setup failure closes the client and preserves the connection error', async () => {
  const failure = new Error('connection failed');
  let ended = 0;
  const driver: PgDriver = {
    Client: class {
      on() {}
      async connect() {
        throw failure;
      }
      async query() {
        return { rows: [] };
      }
      async end() {
        ended++;
        throw new Error('cleanup failed');
      }
    },
  };
  const connection = resolveConnection({ env: { DB_HOST: 'fixture', DB_PORT: '5432' } });
  await assert.rejects(connect(driver, connection), (error) => error === failure);
  assert.equal(ended, 1);
});

for (const stage of ['connect', 'select database']) {
  test(`MongoDB releases the client on a failed ${stage} and preserves the setup error`, async () => {
    const failure = new Error(stage);
    const closes: (boolean | undefined)[] = [];
    const driver: MongoDriver = {
      MongoClient: class {
        async connect() {
          if (stage === 'connect') throw failure;
        }
        db(): never {
          throw failure;
        }
        async close(force?: boolean) {
          closes.push(force);
          throw new Error('cleanup failed');
        }
      },
    };
    const connection = resolveConnection({ env: { DB_HOST: 'fixture', DB_PORT: '27017', DB_NAME: 'shop' } });
    await assert.rejects(connect(driver, connection), (error) => error === failure);
    assert.deepEqual(closes, [true]);
  });
}

test('MongoDB reuses the selected database after an explicit command override', async () => {
  const selected: string[] = [];
  const driver: MongoDriver = {
    MongoClient: class {
      async connect() {}
      db(databaseName = 'default') {
        selected.push(databaseName);
        async function command<Result>(): Promise<Result>;
        async function command(): Promise<unknown> {
          return databaseName;
        }
        return { databaseName, command };
      }
      async close() {}
    },
  };
  for (const name of ['', 'shop']) {
    const connection = resolveConnection({ env: { DATABASE_URL: `mongodb://localhost/${name}` } });
    const adapter = await connect(driver, connection);
    assert.ok(adapter.engine === 'mongo');
    assert.equal(adapter.databaseName, name || 'default');
    assert.equal(await adapter.command({ ping: 1 }, 'admin'), 'admin');
    assert.equal(await adapter.command({ ping: 1 }), adapter.databaseName);
    await adapter.close();
  }
  assert.deepEqual(selected, ['default', 'admin', 'shop', 'admin']);
});

test('client query timeouts leave room for the server measurement limit', async () => {
  const timeouts: number[] = [];
  const postgres: PgDriver = {
    Client: class {
      constructor(options: ConstructorParameters<PgDriver['Client']>[0]) {
        timeouts.push(options.query_timeout);
      }
      on() {}
      async connect() {}
      async query() {
        return { rows: [] };
      }
      async end() {}
    },
  };
  await connect(postgres, resolveConnection({ env: { DATABASE_URL: sentinelUrl } }));
  const mysql: MysqlDriver = {
    createConnection: async () => ({
      query: async ({ sql, timeout }, params) => {
        timeouts.push(timeout);
        assert.equal(sql, 'SELECT ?');
        assert.deepEqual(params, [1]);
        return [[], undefined];
      },
      end: async () => {},
      destroy: () => {},
    }),
  };
  const adapter = await connect(mysql, resolveConnection({ env: mysqlParts }));
  assert.ok(adapter.engine === 'mysql');
  await adapter.query('SELECT ?', [1]);
  const urls: string[] = [];
  const mongo: MongoDriver = {
    MongoClient: class {
      constructor(url: string, options: ConstructorParameters<MongoDriver['MongoClient']>[1]) {
        urls.push(url);
        timeouts.push(options.socketTimeoutMS);
      }
      async connect() {}
      db() {
        return {
          databaseName: 'shop',
          command: async () => assert.fail('Expected a native cursor'),
          runCursorCommand: () => ({ toArray: async () => [] }),
        };
      }
      async close() {}
    },
  };
  const database = await connect(mongo, resolveConnection({ env: { DATABASE_URL: 'mongodb://localhost/shop' } }));
  assert.ok(database.engine === 'mongo');
  assert.deepEqual(await database.cursor?.({ listCollections: 1 }), []);
  for (const host of ['::1', '[::1]']) {
    await connect(mongo, resolveConnection({ env: { DB_HOST: host, DB_PORT: '27017', DB_NAME: 'shop' } }));
  }
  assert.deepEqual(urls, ['mongodb://localhost/shop', 'mongodb://[::1]:27017/shop', 'mongodb://[::1]:27017/shop']);
  assert.equal(timeouts.length, 5);
  assert.ok(timeouts.every((timeout) => timeout > 30_000 && Number.isFinite(timeout)));
});

test('ambiguous authority credentials and query secrets are both redacted', () => {
  for (const candidate of ['12345?a=1', 'p?a=1@b']) {
    const connection = resolveConnection({
      env: { DATABASE_URL: `postgres://user:${candidate}@db.internal:5432/app` },
    });
    assert.equal(connection.redact(candidate), '[redacted]');
    assert.equal(connection.redact('db.internal'), '[redacted]');
  }
  const query = resolveConnection({ env: { DATABASE_URL: 'postgres://db.internal:5432?token=value@other' } });
  assert.equal(query.redact('value@other'), '[redacted]');
  assert.equal(query.redact('db.internal'), '[redacted]');
});

test('redacts unescaped question marks in passwords and sensitive query options', () => {
  const base = 'postgresql://tester:sentinel?secret@sentinel-host:5432/shop';
  const options =
    'ssl&password=secret%40one&token=second+secret&SSLPassword=secret%21three&token=last@token&awsSessionToken=sessionValue';
  for (const address of [base, 'postgresql://sentinel-host:5432/shop']) {
    const connection = resolveConnection({ env: { DATABASE_URL: `${address}?${options}` } });
    assert.equal(connection.databaseName, 'shop');
    for (const value of [
      'sentinel-host',
      'secret@one',
      'secret%40one',
      'second+secret',
      'second secret',
      'secret!three',
      'secret%21three',
      'last@token',
      'sessionValue',
    ]) {
      assert.equal(connection.redact(value), '[redacted]');
    }
    if (address === base) assert.equal(connection.redact('sentinel?secret'), '[redacted]');
  }
});

test('--url-env names another variable, and an unset named variable is a usage error', () => {
  const env = { STAGING_DB: 'mysql://u:p@h/app', DATABASE_URL: sentinelUrl };
  assert.equal(resolveConnection({ env, urlEnv: 'STAGING_DB' }).engine, 'mysql');
  assert.throws(() => resolveConnection({ env, urlEnv: 'MISSING_DB' }), DbUsageError);
});

test('falls back to DB_HOST style variables and redacts them too', () => {
  const env = {
    DB_HOST: 'sentinel-host',
    DB_PORT: '3306',
    DB_USERNAME: 'sentinel_user',
    DB_PASSWORD: 'sentinel_password',
    DB_DATABASE: 'school',
  };
  const connection = resolveConnection({ env });
  assert.equal(connection.engine, 'mysql');
  assert.deepEqual(connection.parts, {
    host: 'sentinel-host',
    port: '3306',
    user: 'sentinel_user',
    password: 'sentinel_password',
    database: 'school',
  });
  assert.deepEqual(connection.envVarNames, ['DB_HOST', 'DB_PORT', 'DB_USERNAME', 'DB_PASSWORD', 'DB_DATABASE']);
  assert.equal(connection.redact('sentinel_user@sentinel-host sentinel_password'), '[redacted]@[redacted] [redacted]');
  assert.throws(() => resolveConnection({ env: { DB_HOST: 'h', DB_PORT: '6000' } }), /--engine/);
  assert.equal(resolveConnection({ env: { DB_HOST: 'h' }, engine: 'postgres' }).engine, 'postgres');
});

test('discrete DB_PORT accepts only decimal TCP ports, even with an explicit engine', () => {
  for (const engine of ['mysql', 'postgres', 'mongo'] as const) {
    const resolvePort = (port: string) => resolveConnection({ env: { DB_HOST: 'fixture', DB_PORT: port }, engine });
    for (const invalid of ['0', '-1', '65536', '1.5', '1e3', ' 443', 'invalid']) {
      assert.throws(
        () => resolvePort(invalid),
        (error) => error instanceof DbUsageError && /DB_PORT/.test(error.message),
      );
    }
    for (const valid of ['1', '65535']) assert.equal(resolvePort(valid).engine, engine);
  }
});

test('--env-file is parsed without touching process.env', () => {
  const before = process.env.DATABASE_URL;
  const connection = resolveConnection({
    env: {},
    envFile: '.env.staging',
    readFile: (file) => {
      assert.equal(file, '.env.staging');
      return `# staging\nDATABASE_URL="${sentinelUrl}"\n`;
    },
  });
  assert.equal(connection.url, sentinelUrl);
  assert.equal(process.env.DATABASE_URL, before);
  assert.throws(
    () =>
      resolveConnection({
        env: {},
        envFile: 'x',
        readFile: () => {
          throw new Error('ENOENT');
        },
      }),
    DbUsageError,
  );
});

test('usage errors never echo the connection values', () => {
  const unparseable = 'sentinel_password_without_scheme';
  const unsupported = 'redis://sentinel_user:sentinel_password@sentinel-host';
  for (const value of [unparseable, unsupported]) {
    assert.throws(
      () => resolveConnection({ env: { DATABASE_URL: value } }),
      (error) => error instanceof DbUsageError && !/sentinel/.test(error.message),
    );
  }
  assert.throws(() => resolveConnection({ env: { DATABASE_URL: sentinelUrl }, engine: 'mysql' }), /does not match/);
  assert.throws(() => resolveConnection({ env: {} }), /No connection/);
});

test('resolves the driver from the project, not from this package', (t) => {
  const root = temporaryProject(t, { pg: 'module.exports = { fromProject: true };' });
  assert.deepEqual(loadDriver('postgres', root), { fromProject: true });
  assert.equal(findProjectRoot(path.join(root, 'node_modules', 'pg')), path.join(root, 'node_modules', 'pg'));
  assert.equal(findProjectRoot(root), root);
});

test('the project root stops at the Git work tree instead of a package.json above it', (t) => {
  const outer = tempDirectory(t, 'loadwise-db-root-');
  const repository = path.join(outer, 'repository');
  fs.mkdirSync(path.join(repository, '.git'), { recursive: true });
  fs.mkdirSync(path.join(repository, 'src'));
  fs.writeFileSync(path.join(outer, 'package.json'), '{}');
  assert.equal(findProjectRoot(path.join(repository, 'src')), repository);
});

test('uses mongoose.mongo when the mongodb package is not a direct dependency', (t) => {
  const root = temporaryProject(t, { mongoose: 'module.exports = { mongo: { MongoClient: "inner" } };' });
  // Node also resolves from parent directories, so a stray ~/node_modules/mongodb would win, as it
  // would for the app.
  const strayMongodb = (() => {
    try {
      return Boolean(createRequire(path.join(root, 'package.json')).resolve('mongodb'));
    } catch {
      return false;
    }
  })();
  if (strayMongodb) return t.skip('a parent directory of the temp folder has node_modules/mongodb');
  assert.deepEqual(loadDriver('mongo', root), { MongoClient: 'inner' });
});

test('a missing driver is a usage error naming the package', (t) => {
  const root = temporaryProject(t);
  assert.throws(
    () => loadDriver('postgres', root),
    (error) =>
      error instanceof DbUsageError &&
      error.message ===
        "`pg` is not installed in this project. `db` uses the project's own driver; install it there or run from the project root.",
  );
  assert.throws(() => loadDriver('mysql', root), /`mysql2` is not installed/);
});

test('passes allowPublicKeyRetrieval to mysql2 only when DB_ALLOW_PUBLIC_KEY_RETRIEVAL=1', async () => {
  const cases: [optIn: string | undefined, expected: boolean][] = [
    [undefined, false],
    ['0', false],
    ['true', false],
    ['1', true],
  ];
  for (const [optIn, expected] of cases) {
    const env = optIn === undefined ? mysqlParts : { ...mysqlParts, DB_ALLOW_PUBLIC_KEY_RETRIEVAL: optIn };
    const { driver, calls } = fakeMysql();
    await connect(driver, resolveConnection({ env }));
    assert.equal('allowPublicKeyRetrieval' in calls[0], expected, `opt-in value ${String(optIn)}`);
    if (expected) assert.equal(calls[0].allowPublicKeyRetrieval, true);
  }
  const { driver, calls } = fakeMysql();
  await connect(
    driver,
    resolveConnection({ env: { DATABASE_URL: 'mysql://u:p@h/app', DB_ALLOW_PUBLIC_KEY_RETRIEVAL: '1' } }),
  );
  assert.deepEqual(calls[0], {
    uri: 'mysql://u:p@h/app',
    allowPublicKeyRetrieval: true,
    connectTimeout: 10_000,
    multipleStatements: false,
  });
});

test('a refused public key retrieval explains TLS, the opt-in and the risk', async () => {
  const refusal = Object.assign(new Error('Authentication requires secure connection'), {
    code: 'PUBLIC_KEY_RETRIEVAL_NOT_ALLOWED',
  });
  await assert.rejects(
    connect(fakeMysql(refusal).driver, resolveConnection({ env: mysqlParts })),
    (error) =>
      error instanceof DbUsageError &&
      /Connect with TLS \(preferred\)/.test(error.message) &&
      /DB_ALLOW_PUBLIC_KEY_RETRIEVAL=1/.test(error.message) &&
      /\?allowPublicKeyRetrieval=true/.test(error.message) &&
      /man-in-the-middle/.test(error.message),
  );
  const other = Object.assign(new Error('Access denied'), { code: 'ER_ACCESS_DENIED_ERROR' });
  await assert.rejects(
    connect(fakeMysql(other).driver, resolveConnection({ env: mysqlParts })),
    (error) => error === other,
  );
});
