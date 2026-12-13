import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { isTempRoot } from '../../shared/project-root.js';
import type { Node } from 'typescript';
import type {
  MigrationDiscovery,
  MigrationFile,
  MigrationFileFramework,
  MigrationGroup,
} from '../types/migration-files.js';
import type { MigrationDialect } from '../types/migration-operations.js';
import { parseJsonFile } from '../../shared/system/read-json.js';
import { isRecord } from '../../shared/system/is-record.js';
import { MYSQL_PACKAGES, POSTGRES_PACKAGES, SQLITE_PACKAGES, SQL_SERVER_PACKAGES } from './driver-packages.js';

interface PackageJson {
  prisma?: { schema?: string };
  dependencies: Record<string, unknown>;
  devDependencies: Record<string, unknown>;
}

interface DiscoverOptions {
  dialect?: MigrationDialect;
}

interface CollectOptions extends DiscoverOptions {
  cwd?: string;
}

const SKIPPED_DIRECTORIES = new Set(['node_modules', 'dist', 'build', 'coverage']);
// Searching for migrations folders also skips build output and sample code: a `migrations` folder under
// test fixtures or examples is not the project's own. Naming such a folder explicitly still checks it.
const SKIPPED_SEARCH_DIRECTORIES = new Set(['out', 'fixtures', '__fixtures__', 'examples']);
// Migration folders sit near the project root; deeper trees are vendored code or build output.
const MAX_SEARCH_DEPTH = 6;
const MIGRATION_EXTENSION = /\.(?:sql|[cm]?[jt]s)$/i;
const NON_MIGRATION_FILE = /\.d\.[cm]?ts$|[.-](?:spec|test)\.[cm]?[jt]s$/i;
const DRIZZLE_CONFIGS = ['drizzle.config.ts', 'drizzle.config.js', 'drizzle.config.mjs', 'drizzle.config.cjs'];
const KNEX_CONFIGS = ['knexfile.ts', 'knexfile.js', 'knexfile.mjs', 'knexfile.cjs'];
const DIALECT_NAMES: Record<string, MigrationDialect> = {
  postgresql: 'postgres',
  postgres: 'postgres',
  pg: 'postgres',
  cockroachdb: 'postgres',
  mysql: 'mysql',
  mariadb: 'mysql',
  singlestore: 'mysql',
  sqlite: 'sqlite',
  sqlite3: 'sqlite',
  'better-sqlite3': 'sqlite',
  sqlserver: 'sqlserver',
  mssql: 'sqlserver',
};

function isDirectory(target: string) {
  try {
    return fs.statSync(target).isDirectory();
  } catch {
    return false;
  }
}

function readText(file: string) {
  try {
    return fs.readFileSync(file, 'utf8');
  } catch {
    return null;
  }
}

function isSkippedDirectory(name: string) {
  return name.startsWith('.') || SKIPPED_DIRECTORIES.has(name);
}

function isMigrationFile(name: string) {
  return MIGRATION_EXTENSION.test(name) && !NON_MIGRATION_FILE.test(name);
}

// Linked files are read (some projects link migrations in); linked directories are not followed, to
// avoid cycles.
function isSymlinkedFile(entry: fs.Dirent, target: string) {
  if (!entry.isSymbolicLink()) return false;
  try {
    return fs.statSync(target).isFile();
  } catch {
    return false;
  }
}

function listFilesRecursively(directory: string): string[] {
  const files: string[] = [];
  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(directory, { withFileTypes: true });
  } catch {
    return files;
  }
  for (const entry of entries) {
    const target = path.join(directory, entry.name);
    if (entry.isDirectory()) {
      if (!isSkippedDirectory(entry.name)) files.push(...listFilesRecursively(target));
    } else if (isMigrationFile(entry.name) && (entry.isFile() || isSymlinkedFile(entry, target))) files.push(target);
  }
  return files;
}

function isSkippedSearchDirectory(name: string) {
  return isSkippedDirectory(name) || SKIPPED_SEARCH_DIRECTORIES.has(name);
}

function findMigrationDirectories(root: string) {
  const found: string[] = [];
  const walk = (directory: string, depth: number) => {
    let entries: fs.Dirent[];
    try {
      entries = fs.readdirSync(directory, { withFileTypes: true });
    } catch {
      return;
    }
    for (const entry of entries) {
      if (!entry.isDirectory() || isSkippedSearchDirectory(entry.name)) continue;
      const target = path.join(directory, entry.name);
      if (entry.name.toLowerCase() === 'migrations') found.push(target);
      else if (depth < MAX_SEARCH_DEPTH) walk(target, depth + 1);
    }
  };
  walk(root, 0);
  return found;
}

// String-valued properties of object literals in a config module, read without executing it.
function readConfigStrings(file: string, propertyNames: readonly string[]) {
  const text = readText(file);
  if (text === null) return {};
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  const values: Record<string, string[]> = {};
  const visit = (node: Node) => {
    if (ts.isPropertyAssignment(node)) {
      const name = ts.isIdentifier(node.name) || ts.isStringLiteral(node.name) ? node.name.text : null;
      if (name && propertyNames.includes(name)) {
        const strings = collectStrings(node.initializer);
        if (strings.length > 0) (values[name] ??= []).push(strings.join('/'));
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  return values;
}

// `'dir'` or `path.resolve(import.meta.dirname, 'db', 'migrations')`: the literal parts in order.
function collectStrings(node: Node): string[] {
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return [node.text];
  if (ts.isCallExpression(node)) return node.arguments.flatMap(collectStrings);
  return [];
}

function normalizeDialect(name: unknown): MigrationDialect | null {
  const key = String(name ?? '').toLowerCase();
  return Object.hasOwn(DIALECT_NAMES, key) ? DIALECT_NAMES[key] : null;
}

function prismaProvider(migrationsDirectory: string) {
  const lock = readText(path.join(migrationsDirectory, 'migration_lock.toml'));
  const provider = lock && /^[^\S\r\n\u2028\u2029]*provider\s*=\s*"([^"]+)"/m.exec(lock);
  return provider ? provider[1] : null;
}

function prismaGroups(root: string): MigrationGroup[] {
  const packageJson = readJson(path.join(root, 'package.json'));
  const schemaPath = packageJson?.prisma?.schema;
  const candidates = [
    schemaPath ? path.resolve(root, path.dirname(schemaPath)) : null,
    path.join(root, 'prisma'),
    root,
  ].filter((directory): directory is string => Boolean(directory));
  for (const directory of candidates) {
    const migrations = path.join(directory, 'migrations');
    if (!isDirectory(migrations) || !fs.existsSync(path.join(migrations, 'migration_lock.toml'))) continue;
    const provider = prismaProvider(migrations);
    const files = fs
      .readdirSync(migrations, { withFileTypes: true })
      .filter((entry) => entry.isDirectory())
      .map((entry) => path.join(migrations, entry.name, 'migration.sql'))
      .filter((file) => fs.existsSync(file));
    return [{ framework: 'prisma', directory: migrations, provider, dialect: normalizeDialect(provider), files }];
  }
  return [];
}

function drizzleGroups(root: string): MigrationGroup[] {
  for (const name of DRIZZLE_CONFIGS) {
    const config = path.join(root, name);
    if (!fs.existsSync(config)) continue;
    const values = readConfigStrings(config, ['out', 'dialect', 'driver']);
    const dialectName = values.dialect?.[0] ?? values.driver?.[0] ?? null;
    const directory = path.resolve(root, values.out?.[0] ?? 'drizzle');
    const group = {
      framework: 'drizzle' as const,
      directory,
      provider: dialectName,
      dialect: normalizeDialect(dialectName),
    };
    if (!isDirectory(directory)) return [{ ...group, files: [] }];
    const files = fs
      .readdirSync(directory, { withFileTypes: true })
      .filter((entry) => entry.isFile() && entry.name.toLowerCase().endsWith('.sql'))
      .map((entry) => path.join(directory, entry.name));
    return [{ ...group, files }];
  }
  return [];
}

function configuredDirectories(root: string) {
  const directories: string[] = [];
  for (const name of KNEX_CONFIGS) {
    const values = readConfigStrings(path.join(root, name), ['directory']);
    for (const directory of values.directory ?? []) directories.push(path.resolve(root, directory));
  }
  const sequelize = readConfigStrings(path.join(root, '.sequelizerc'), ['migrations-path']);
  for (const directory of sequelize['migrations-path'] ?? []) directories.push(path.resolve(root, directory));
  return directories.filter(isDirectory);
}

function dependencyRecord(value: unknown): Record<string, unknown> {
  return isRecord(value) ? value : {};
}

// Only the fields discovery reads, each kept when it has the documented type, so a hand-edited
// manifest cannot abort discovery with a type error.
function readJson(file: string): PackageJson | null {
  let parsed: unknown;
  try {
    parsed = parseJsonFile(file);
  } catch {
    return null;
  }
  if (!isRecord(parsed)) return null;
  const { prisma } = parsed;
  return {
    prisma: isRecord(prisma) && typeof prisma.schema === 'string' ? { schema: prisma.schema } : undefined,
    dependencies: dependencyRecord(parsed.dependencies),
    devDependencies: dependencyRecord(parsed.devDependencies),
  };
}

interface PackageDialectHints {
  dialects: MigrationDialect[];
  replacesDevSqlite?: boolean;
  // A SQLite driver next to a Postgres or MySQL driver is usually the local or test database.
  setAsideSqlite?: boolean;
}

// Dialects declared by the nearest package.json that names a database driver.
function packageDialectHints(startDirectory: string, allowDevSqlServer = true): PackageDialectHints {
  let devSqlServer = false;
  for (let directory = path.resolve(startDirectory); ; directory = path.dirname(directory)) {
    if (isTempRoot(directory)) break;
    const packageJson = readJson(path.join(directory, 'package.json'));
    if (packageJson) {
      const dependencies = { ...packageJson.dependencies, ...packageJson.devDependencies };
      const dialects = new Set<MigrationDialect>();
      if (POSTGRES_PACKAGES.some((name) => name in dependencies)) dialects.add('postgres');
      if (MYSQL_PACKAGES.some((name) => name in dependencies)) dialects.add('mysql');
      const production = packageJson.dependencies ?? {};
      const hasProductionPgOrMysql = [...POSTGRES_PACKAGES, ...MYSQL_PACKAGES].some((name) => name in production);
      const hasProductionSqlServer = SQL_SERVER_PACKAGES.some((name) => name in production);
      const hasProductionServer = hasProductionPgOrMysql || hasProductionSqlServer;
      const sqliteDrivers = hasProductionServer ? production : dependencies;
      const listsSqlite = SQLITE_PACKAGES.some((name) => name in sqliteDrivers);
      const setAsideSqlite = listsSqlite && dialects.size > 0;
      if (listsSqlite && !setAsideSqlite) dialects.add('sqlite');
      if (hasProductionSqlServer) dialects.add('sqlserver');
      if (dialects.size > 0) {
        const replacesDevSqlite =
          hasProductionSqlServer &&
          !hasProductionPgOrMysql &&
          !dialects.has('sqlite') &&
          SQLITE_PACKAGES.some((name) => name in dependencies);
        return { dialects: [...dialects], replacesDevSqlite, setAsideSqlite };
      }
      devSqlServer ||= allowDevSqlServer && SQL_SERVER_PACKAGES.some((name) => name in dependencies);
    }
    if (path.dirname(directory) === directory) break;
  }
  return { dialects: devSqlServer ? ['sqlserver'] : [] };
}

type DialectSelection = Pick<MigrationFile, 'dialect' | 'requireContainedRead'>;

function resolveProjectDialect(root: string, groups: MigrationGroup[], notes: string[]): DialectSelection {
  const fromConfigs = new Set(
    groups.map((group) => group.dialect).filter((dialect): dialect is MigrationDialect => dialect !== null),
  );
  const {
    dialects: fromPackages,
    replacesDevSqlite,
    setAsideSqlite,
  } = packageDialectHints(root, fromConfigs.size === 0);
  const sqlServerOnly = fromPackages.length === 1 && fromPackages[0] === 'sqlserver';
  const usePackageHints = fromPackages.length > 0 && (!sqlServerOnly || fromConfigs.size === 0);
  const candidates = usePackageHints ? new Set(fromPackages) : fromConfigs;
  if (candidates.size === 1) {
    const [dialect] = candidates;
    if (usePackageHints && setAsideSqlite) {
      notes.push(
        `Checked migrations as ${dialect}: package.json lists a ${dialect} driver and a SQLite driver. Pass --dialect sqlite to check them as SQLite.`,
      );
    }
    // A framework fallback can change the parser, but it does not authorize a wider file read.
    return !usePackageHints && replacesDevSqlite ? { dialect, requireContainedRead: true } : { dialect };
  }
  if (candidates.size > 1) {
    throw new Error(
      'This project uses multiple migration dialects. Pass --dialect postgres, mysql, sqlite, or sqlserver.',
    );
  }
  throw new Error(
    'Cannot tell the database dialect of these migrations. Pass --dialect postgres, mysql, sqlite, or sqlserver.',
  );
}

function sortedUnique(files: readonly string[]) {
  return [...new Set(files.map((file) => path.resolve(file)))].sort((left, right) =>
    left.localeCompare(right, 'en', { numeric: true }),
  );
}

// Prisma and Drizzle folders are recognized by their files, so explicit paths get the same
// framework.
function frameworkForSqlFile(file: string, drizzleDirectories: ReadonlySet<string>): MigrationFileFramework {
  const directory = path.dirname(file);
  if (path.basename(file) === 'migration.sql' && fs.existsSync(path.join(directory, '..', 'migration_lock.toml'))) {
    return 'prisma';
  }
  if (drizzleDirectories.has(directory) || fs.existsSync(path.join(directory, 'meta', '_journal.json'))) {
    return 'drizzle';
  }
  return 'sql';
}

function groupFiles(
  root: string,
  groups: MigrationGroup[],
  explicitDialect: MigrationDialect | undefined,
  notes: string[],
  hintGroups = groups,
): MigrationFile[] {
  const drizzleDirectories = new Set(
    groups.filter((group) => group.framework === 'drizzle').map((group) => group.directory),
  );
  let projectDialect: DialectSelection | undefined;
  const files = new Map<string, MigrationFile>();
  for (const group of groups) {
    for (const file of sortedUnique(group.files)) {
      if (files.has(file)) continue;
      const framework = file.toLowerCase().endsWith('.sql') ? frameworkForSqlFile(file, drizzleDirectories) : 'code';
      const prismaDialect =
        framework === 'prisma' ? normalizeDialect(prismaProvider(path.dirname(path.dirname(file)))) : null;
      const knownDialect = explicitDialect ?? prismaDialect ?? group.dialect;
      const selection = knownDialect
        ? { dialect: knownDialect }
        : (projectDialect ??= resolveProjectDialect(root, hintGroups, notes));
      files.set(file, { path: file, framework, ...selection });
    }
  }
  return [...files.values()].sort((left, right) => left.path.localeCompare(right.path, 'en', { numeric: true }));
}

function discoverGroups(root: string) {
  const groups: MigrationGroup[] = [...prismaGroups(root), ...drizzleGroups(root)];
  const claimed = new Set(groups.map((group) => group.directory));
  const directories = [...configuredDirectories(root), ...findMigrationDirectories(root)];
  for (const directory of directories) {
    if (claimed.has(directory)) continue;
    claimed.add(directory);
    groups.push({ framework: 'directory', directory, dialect: null, files: listFilesRecursively(directory) });
  }
  return groups;
}

function unsupportedProviders(groups: MigrationGroup[]) {
  return groups
    .filter((group) => group.provider && !group.dialect && group.files.length > 0)
    .map((group) => `${group.framework} ${group.provider}`);
}

// Returns the ordered migration files with their framework and dialect.
function discoverMigrations(root: string, { dialect }: DiscoverOptions = {}): MigrationDiscovery {
  const allGroups = discoverGroups(root);
  const groups = allGroups.filter((group) => group.files.length > 0);
  const skipped = dialect ? [] : unsupportedProviders(groups);
  const supported = groups.filter((group) => dialect || !group.provider || group.dialect);
  const notes: string[] = [];
  return { files: groupFiles(root, supported, dialect, notes, allGroups), skipped, notes };
}

// Explicit file and directory arguments; a directory is discovered as a project or read as a
// migration folder.
function collectPaths(
  paths: readonly string[],
  { dialect, cwd = process.cwd() }: CollectOptions = {},
): MigrationDiscovery {
  const files: MigrationFile[] = [];
  const skipped: string[] = [];
  const notes: string[] = [];
  for (const input of paths) {
    const target = path.resolve(cwd, input);
    if (!fs.existsSync(target)) throw new Error('Migration path does not exist: ' + input);
    if (isDirectory(target)) {
      const discovered = discoverMigrations(target, { dialect });
      skipped.push(...discovered.skipped);
      notes.push(...discovered.notes);
      if (discovered.files.length > 0) files.push(...discovered.files);
      else {
        const group: MigrationGroup = {
          framework: 'directory',
          directory: target,
          dialect: null,
          files: listFilesRecursively(target),
        };
        files.push(...groupFiles(target, [group], dialect, notes));
      }
    } else {
      const group: MigrationGroup = {
        framework: 'directory',
        directory: path.dirname(target),
        dialect: null,
        files: [target],
      };
      files.push(...groupFiles(path.dirname(target), [group], dialect, notes));
    }
  }
  const unique = new Map<string, MigrationFile>(files.map((file) => [file.path, file]));
  return { files: [...unique.values()], skipped, notes: [...new Set(notes)] };
}

export { discoverMigrations, collectPaths, readConfigStrings };
