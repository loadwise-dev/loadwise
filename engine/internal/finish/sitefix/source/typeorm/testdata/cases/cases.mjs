const save = 'typeorm-load-then-save';
const saveBody = (load = 'findOneBy({ id })', guard = "  if (!user) throw new Error('missing');\n", steps = '  user.name = name;\n') =>
  `export async function rename(users: Repository<User>, id: number, name: string) {\n  const user = await users.${load};\n${guard}${steps}  await users.save(user);\n}\n`;
const column = '  @Column() name!: string;\n';
const deleted = '  @DeleteDateColumn() deletedAt!: Date;\n';
const entity = (name, members, base = '') => `@Entity()\nexport class ${name}${base ? ` extends ${base}` : ''} {\n${members}}\n`;
const typeormImport = (names) => `import { ${names} } from 'typeorm';\n`;
const saved = 'await users.|save(';
const exists = 'typeorm-existence-materialization';
const clone = 'json-roundtrip-clone';
const count = 'prisma-count-for-existence';
const list = 'unbounded-list-query';
const listMessage = '`find()` has no row limit';

export default [
  // The entity decides whether the update needs a soft-delete filter.
  { name: 'save-local-entity', rule: save, at: saved, source: typeormImport('Repository') + entity('User', column) + saveBody() },
  {
    name: 'save-local-soft-delete',
    rule: save,
    at: saved,
    source: typeormImport('Repository') + entity('User', column + deleted) + saveBody(),
  },
  {
    name: 'save-local-base-class',
    rule: save,
    at: saved,
    source: typeormImport('Repository') + entity('Base', deleted) + entity('User', column, 'Base') + saveBody(),
  },
  {
    name: 'save-imported-entity',
    rule: save,
    at: saved,
    source: `${typeormImport('Repository')}import { User } from './user.entity';\n${saveBody()}`,
    files: { 'user.entity.ts': entity('User', column) },
  },
  {
    name: 'save-imported-soft-delete',
    rule: save,
    at: saved,
    source: `${typeormImport('Repository')}import { User } from './entities';\n${saveBody()}`,
    files: {
      'entities/index.ts': "export * from './team';\nexport { Person as User } from './person';\n",
      'entities/team.ts': entity('Team', column),
      'entities/person.ts': `import { Base } from './base.js';\n${entity('Person', column, 'Base')}`,
      'entities/base.ts': entity('Base', deleted),
    },
  },
  {
    name: 'save-aliased-entity',
    rule: save,
    file: 'src/a.ts',
    at: saved,
    source: `${typeormImport('Repository')}import { User } from '@app/user';\n${saveBody()}`,
    files: {
      'tsconfig.json': '{\n  // comments are allowed\n  "compilerOptions": { "baseUrl": ".", "paths": { "@app/*": ["src/model/*"] } },\n}\n',
      'src/model/user.ts': entity('User', column + deleted),
    },
  },
  {
    name: 'save-base-url-entity',
    rule: save,
    file: 'src/a.ts',
    at: saved,
    source: `${typeormImport('Repository')}import { User } from 'src/model/user';\n${saveBody()}`,
    files: {
      'tsconfig.json': '{ "extends": "./tsconfig.base.json" }\n',
      'tsconfig.base.json': '{ "compilerOptions": { "baseUrl": "." } }\n',
      'src/model/user.ts': entity('User', column),
    },
  },
  {
    // A class that cannot be resolved is not read, so the soft-delete column stays unknown.
    name: 'save-package-base-class',
    rule: save,
    at: saved,
    source: `${typeormImport('Repository')}import { Base } from 'some-package';\n${entity('User', column, 'Base')}${saveBody()}`,
  },
  {
    name: 'save-inheritance-cycle',
    rule: save,
    at: saved,
    source: `${typeormImport('Repository')}import { User } from './user';\n${saveBody()}`,
    files: {
      'user.ts': `import { Other } from './other';\n${entity('User', column, 'Other')}`,
      'other.ts': `import { User } from './user';\n${entity('Other', column, 'User')}`,
    },
  },
  {
    name: 'save-or-fail',
    rule: save,
    at: saved,
    source: typeormImport('Repository') + entity('User', column + deleted) + saveBody('findOneOrFail({ where: { id } })', ''),
  },
  {
    name: 'save-counters-crlf',
    rule: save,
    at: saved,
    source: (typeormImport('Repository') + entity('User', column) + saveBody(undefined, undefined, '  user.visits += 1;\n  user.name = name;\n')).replaceAll(
      '\n',
      '\r\n',
    ),
  },
  {
    name: 'save-return-guard',
    rule: save,
    at: saved,
    source: typeormImport('Repository') + entity('User', column) + saveBody(undefined, '  if (!user) return;\n'),
  },
  // Existence checks.
  {
    name: 'exists-guard',
    rule: exists,
    message: '`Repository.existsBy()`',
    at: 'users.|findOneBy',
    source: 'export async function run(id: number) {\n  const existingUser = await users.findOneBy({ id });\n  if (existingUser) throw new Error();\n}\n',
  },
  {
    name: 'exists-comparison',
    rule: exists,
    message: '`Repository.exists()`',
    at: 'users.|findOne',
    source: 'export async function run(id: number) {\n  const user = await users.findOne({ where: { id } });\n  return user != null;\n}\n',
  },
  {
    name: 'exists-jsdoc-cast',
    rule: exists,
    file: 'a.js',
    message: '`Repository.exists()`',
    at: 'users.|findOne',
    source: 'export async function run(id) {\n  if (/** @type {any} */ (await users.findOne({ where: { id } }))) return 1;\n}\n',
  },
  {
    name: 'projection-multiline',
    rule: 'typeorm-wide-projection',
    message: 'add `select: { id: true, name: true } to avoid',
    at: 'users.|find',
    source: 'export function run() {\n  return users.find({\n    where: { id: 1 },\n  });\n}\n',
  },
  {
    name: 'count-chained',
    rule: 'orm-count-materialization',
    message: 'use `Repository.countBy()`',
    at: '.|length',
    source: 'export async function run() {\n  return 1 + (await users.findBy({ live: true })).length;\n}\n',
  },
  // Small rewrites.
  { name: 'clone-direct', rule: clone, at: 'JSON.|parse', source: 'export const copy = JSON.parse(JSON.stringify({ a: [1, -2, 0x1f, 1e400] }));\n' },
  { name: 'clone-literal', rule: clone, at: 'JSON.|parse', source: 'export const copy = JSON.parse(JSON.stringify({ a: [1, -2, 0x1f, 0b11, 1_000, null] }));\n' },
  {
    name: 'clone-two-step',
    rule: clone,
    at: 'JSON.|parse',
    source: 'export function run() {\n  const text = JSON.stringify({ a: 1 });\n  const copy = JSON.parse(text);\n  return copy;\n}\n',
  },
  { name: 'return-newline', rule: 'return-newline', at: '|return', source: 'export function run() {\n  return\n  build();\n}\n' },
  {
    name: 'return-in-finally',
    rule: 'return-in-finally',
    at: '|return;',
    source: 'export function run() {\n  try {\n    build();\n  } finally {\n    done();\n    return;\n  }\n}\n',
  },
  {
    name: 'count-exists',
    rule: count,
    at: 'user.|count',
    extra: { idField: 'id' },
    source: 'export async function run() {\n  return !(0 < (await prisma.user.count({ where: { live: true }, })));\n}\n',
  },
  {
    name: 'count-missing',
    rule: count,
    at: 'user.|count',
    extra: { idField: 'id' },
    source: 'export async function run() {\n  const none = (await prisma.user.count()) === 0;\n  return none;\n}\n',
  },
  {
    name: 'count-spread-select',
    rule: count,
    at: 'user.|count',
    extra: { idField: 'id' },
    source: 'export async function run(options: object) {\n  return (await prisma.user.count({ ...options })) > 0;\n}\n',
  },
  {
    name: 'unused-count',
    rule: 'typeorm-unused-count',
    at: 'users.|findAndCount',
    source: 'export async function run() {\n  const [rows, _total] = await users.findAndCount({ take: 5 });\n  return rows;\n}\n',
  },
  {
    name: 'unused-rows-hole',
    rule: 'typeorm-unused-count',
    at: 'users.|findAndCount',
    source: 'export async function run() {\n  const [, total] = await users.findAndCount({ take: 5 });\n  return total;\n}\n',
  },
  // JSDoc in JavaScript files types nothing for TypeScript's parser.
  {
    name: 'jsdoc-typed-guard',
    rule: exists,
    file: 'a.js',
    message: '`Repository.existsBy()`',
    at: 'users.|findOneBy',
    source: 'export async function run(id) {\n  /** @type {object | null} */\n  const existing = await users.findOneBy({ id });\n  if (existing) throw new Error();\n}\n',
  },
  {
    name: 'jsdoc-satisfies-guard',
    rule: exists,
    file: 'a.js',
    message: '`Repository.existsBy()`',
    at: 'users.|findOneBy',
    source: 'export async function run(id) {\n  /** @satisfies {object | null} */\n  const existing = await users.findOneBy({ id });\n  if (existing) throw new Error();\n}\n',
  },
  {
    name: 'jsdoc-cast-count',
    rule: 'orm-count-materialization',
    file: 'a.js',
    message: 'use `Repository.countBy()`',
    at: '.|length',
    source: 'export async function run() {\n  const live = /** @type {object[]} */ (await users.findBy({ live: true })).length;\n  return live;\n}\n',
  },
  {
    name: 'jsdoc-typed-rows',
    rule: 'typeorm-unused-count',
    file: 'a.js',
    at: 'users.|findAndCount',
    source: 'export async function run() {\n  /** @type {[object[], number]} */\n  const [rows, _total] = await users.findAndCount({ take: 5 });\n  return rows;\n}\n',
  },
  {
    name: 'jsdoc-typed-repository',
    rule: save,
    file: 'a.js',
    at: saved,
    source: `${typeormImport('Repository')}${entity('User', '')}/** @type {Repository<User>} */\nconst users = makeRepository();\nexport async function rename(id, name) {\n  const user = await users.findOneBy({ id });\n  if (!user) throw new Error('missing');\n  user.name = name;\n  await users.save(user);\n}\n`,
  },
  {
    name: 'jsdoc-typed-load',
    rule: save,
    file: 'a.js',
    at: saved,
    source: `${typeormImport('Repository')}${entity('User', '')}const users = dataSource.getRepository(User);\nexport async function rename(id, name) {\n  /** @type {User | null} */\n  const user = await users.findOneBy({ id });\n  if (!user) throw new Error('missing');\n  user.name = name;\n  await users.save(user);\n}\n`,
  },
  // List queries.
  { name: 'list-typeorm', rule: list, message: listMessage, at: 'users.|find', source: `${typeormImport('Repository')}export const run = () => users.find({ where: { live: true } });\n` },
  { name: 'list-mongoose', rule: list, message: listMessage, at: 'User.|find', source: 'export const run = () => User.find({ live: true }).sort({ id: 1 });\n' },
  {
    name: 'list-prisma',
    rule: list,
    message: listMessage,
    extra: { rowLimitKey: 'take' },
    at: 'user.|findMany',
    source: 'export const run = () => prisma.user.findMany();\n',
  },
];
