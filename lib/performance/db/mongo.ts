import { inspectCatalog, tableKey } from './checks.js';
import type { MongoAdapter, MongoCommand } from '../types/db-connection.js';
import type { IndexKey } from '../types/db-model.js';
import type { SnapshotIndex, SnapshotTables } from '../types/db-snapshot.js';

// The parts of MongoDB's command replies that `db` reads.
interface MongoIndexSpec {
  name: string;
  key?: Record<string, number | string>;
  unique?: boolean;
  expireAfterSeconds?: number;
  partialFilterExpression?: unknown;
  hidden?: boolean;
  sparse?: boolean;
  collation?: unknown;
}

interface MongoIndexStat {
  name: string;
  accesses?: { ops?: number | string; since?: string | number | Date };
}

interface MongoProfiledOperation {
  ns?: string;
  docsExamined?: number | string;
  nreturned?: number | string;
}

interface MongoCollectionEntry {
  name: string;
}

interface MongoCollectionStats {
  storageStats?: { count?: number | string; size?: number | string };
}

interface MongoCursorResult<Item> {
  cursor?: { id?: unknown; firstBatch?: Item[] };
}

interface MongoGateway {
  engine: 'mongo';
  databaseName: string;
  command<Result>(document: MongoCommand): Promise<Result>;
  cursor<Item>(document: MongoCommand): Promise<Item[]>;
  close(): Promise<void>;
  destroy(): Promise<void>;
}

const maxTimeMs = 5000;
const cursorBatchSize = 10_000;
const profiledOperationLimit = 200;
const statisticsStages = new Set(['$indexStats', '$collStats']);

class MongoRefusal extends Error {}

function onlyKeys(document: MongoCommand, allowed: readonly string[]) {
  return Object.keys(document).every((key) => allowed.includes(key));
}

// The command allowlist of design 4.2. Anything else is refused before it reaches the driver.
function validateCommand(document: MongoCommand): void {
  const name = Object.keys(document)[0];
  const value = document[name];
  switch (name) {
    case 'ping':
    case 'buildInfo':
      if (value === 1 && onlyKeys(document, [name])) return;
      break;
    case 'listCollections':
      if (value === 1 && onlyKeys(document, [name, 'filter', 'nameOnly', 'cursor'])) return;
      break;
    case 'listIndexes':
      if (typeof value === 'string' && onlyKeys(document, [name, 'cursor'])) return;
      break;
    case 'aggregate': {
      const { pipeline } = document;
      const stage = Array.isArray(pipeline) && pipeline.length === 1 ? Object.keys(pipeline[0] ?? {}) : [];
      if (
        stage.length === 1 &&
        statisticsStages.has(stage[0]) &&
        onlyKeys(document, [name, 'pipeline', 'cursor', 'maxTimeMS'])
      ) {
        return;
      }
      break;
    }
    case 'find':
      if (
        value === 'system.profile' &&
        onlyKeys(document, [name, 'filter', 'projection', 'sort', 'limit', 'batchSize', 'maxTimeMS'])
      )
        return;
      break;
    case 'profile':
      // Reading the level is -1; any other value would change it.
      if (value === -1 && onlyKeys(document, [name])) return;
      break;
    default:
  }
  throw new MongoRefusal(`MongoDB command ${String(name)} is not on the read-only allowlist.`);
}

function createMongoGateway(adapter: MongoAdapter): MongoGateway {
  return {
    engine: 'mongo',
    databaseName: adapter.databaseName,
    async command<Result>(document: MongoCommand) {
      validateCommand(document);
      return adapter.command<Result>(document);
    },
    async cursor<Item>(document: MongoCommand) {
      validateCommand(document);
      // Native cursors keep the original session and server for every getMore.
      return adapter.cursor ? adapter.cursor<Item>(document) : readSingleBatch<Item>(adapter, document);
    },
    close: () => adapter.close(),
    destroy: () => adapter.destroy(),
  };
}

// A second command on a legacy driver cannot guarantee the original server or session.
async function readSingleBatch<Item>(adapter: MongoAdapter, document: MongoCommand): Promise<Item[]> {
  const { cursor } = await adapter.command<MongoCursorResult<Item>>(document);
  if (!Array.isArray(cursor?.firstBatch)) throw new MongoRefusal('Missing MongoDB cursor batch.');
  if (String(cursor.id) !== '0')
    throw new MongoRefusal('Reading more MongoDB results requires a driver with runCursorCommand.');
  return cursor.firstBatch;
}

function keyEntries(index: Pick<MongoIndexSpec, 'key'>) {
  return Object.entries(index.key ?? {});
}

function isPlainKey(index: MongoIndexSpec) {
  return keyEntries(index).every(([, direction]) => direction === 1 || direction === -1);
}

async function profiledCollectionScans(gateway: MongoGateway, notes: string[]) {
  const level = await gateway.command<{ was?: number | string } | undefined>({ profile: -1 });
  if (!(Number(level?.was) > 0)) {
    notes.push('The MongoDB profiler is off; `db` never enables it, so observed collection scans are not reported.');
    return [];
  }
  return gateway.cursor<MongoProfiledOperation>({
    find: 'system.profile',
    filter: { planSummary: 'COLLSCAN' },
    projection: { ns: 1, docsExamined: 1, nreturned: 1 },
    sort: { ts: -1 },
    limit: profiledOperationLimit,
    batchSize: profiledOperationLimit,
    maxTimeMS: maxTimeMs,
  });
}

async function collectionInfo(gateway: MongoGateway, collection: string) {
  const cursor = { batchSize: cursorBatchSize };
  const [stats, specs, indexStats] = await Promise.all([
    gateway.cursor<MongoCollectionStats>({
      aggregate: collection,
      pipeline: [{ $collStats: { storageStats: {} } }],
      cursor,
      maxTimeMS: maxTimeMs,
    }),
    gateway.cursor<MongoIndexSpec>({ listIndexes: collection, cursor }),
    gateway.cursor<MongoIndexStat>({
      aggregate: collection,
      pipeline: [{ $indexStats: {} }],
      cursor,
      maxTimeMS: maxTimeMs,
    }),
  ]);
  let rowEstimate = 0;
  let sizeBytes = 0;
  for (const { storageStats } of stats) {
    rowEstimate += Number(storageStats?.count) || 0;
    sizeBytes += Number(storageStats?.size) || 0;
  }
  return { rowEstimate, sizeBytes, specs, indexStats };
}

function snapshotIndex(spec: MongoIndexSpec): SnapshotIndex {
  const keys = keyEntries(spec).map(([field, direction]): IndexKey =>
    typeof direction === 'number'
      ? { column: field, direction: direction === -1 ? 'desc' : 'asc' }
      : { column: field, opclass: String(direction) },
  );
  const index: SnapshotIndex = {
    name: spec.name,
    keys,
    unique: Boolean(spec.unique),
    primary: spec.name === '_id_',
    method: isPlainKey(spec) ? 'btree' : 'other',
  };
  if (spec.partialFilterExpression) index.predicate = JSON.stringify(spec.partialFilterExpression);
  return index;
}

async function inspectMongo(gateway: MongoGateway, { now = Date.now() }: { now?: number } = {}) {
  const notes = [
    'MongoDB has no transactional index builds, so `db` reports planner and counter data only, no measured before/after.',
  ];
  const databaseName = gateway.databaseName;
  const build = await gateway.command<{ version?: string } | undefined>({ buildInfo: 1 });
  const listed = await gateway.cursor<MongoCollectionEntry>({
    listCollections: 1,
    nameOnly: true,
    filter: { type: 'collection' },
    cursor: { batchSize: cursorBatchSize },
  });
  const collections = listed
    .map((entry) => entry.name)
    .filter((name) => !name.startsWith('system.'))
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const catalog = [];
  const tables: SnapshotTables = {};
  for (const collection of collections) {
    const target = tableKey(databaseName, collection);
    const { rowEstimate, sizeBytes, specs, indexStats } = await collectionInfo(gateway, collection);
    // The driver also returns server metadata and index predicates. Forward only the fields used by the checks.
    catalog.push({
      collection,
      specs: specs.map(
        ({ name, key, unique, expireAfterSeconds, partialFilterExpression, hidden, sparse, collation }) => ({
          name,
          key,
          unique,
          expireAfterSeconds,
          partialFilterExpression: Boolean(partialFilterExpression),
          hidden,
          sparse,
          collation,
        }),
      ),
      indexStats: indexStats.map(({ name, accesses }) => {
        const since = accesses?.since;
        const ops = accesses?.ops;
        return {
          name,
          accesses: {
            since: since == null ? undefined : new Date(since).getTime(),
            ops: typeof ops === 'number' || typeof ops === 'string' ? ops : undefined,
          },
        };
      }),
    });
    tables[target] = {
      rowEstimate,
      sizeBytes,
      indexes: specs.map(snapshotIndex),
      foreignKeys: [],
    };
  }
  const operations = (await profiledCollectionScans(gateway, notes)).map(({ ns, docsExamined, nreturned }) => ({
    ns,
    docsExamined: Number(docsExamined) || 0,
    nreturned: Number(nreturned) || 0,
  }));
  const findings = inspectCatalog({ engine: 'mongo', databaseName, now, collections: catalog, operations });
  return { serverVersion: String(build?.version ?? ''), findings, notes, tables };
}

export { createMongoGateway, validateCommand, MongoRefusal, inspectMongo };
