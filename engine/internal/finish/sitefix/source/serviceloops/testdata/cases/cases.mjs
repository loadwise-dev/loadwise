const rule = 'service-query-in-loop';
const typeorm = 'Consider a batch variant (one `In(ids)` read) outside the loop.';
const prisma = 'Consider a batch variant (one `{ in: ids }` read) outside the loop.';
const redis = '`dropCache()` can run a Redis command while processing an item (cache.ts:1).';
const service = (members, head = '') => `${head}export class UserService {\n${members}\n}\n`;
const typeormImport = "import { Repository } from 'typeorm';\n";

export default [
  // Every item of an awaited Promise.all statement goes into one batch write.
  {
    name: 'write-awaited-promise-all',
    rule,
    message: prisma,
    at: 'await Promise.all(names.map((name) => |addUser',
    source:
      'async function addUser(name: string) {\n  await prisma.user.create({ data: { name } });\n}\n\nexport async function run(names: string[]) {\n  await Promise.all(names.map((name) => addUser(name)));\n}\n',
    related: [{ at: 'prisma.user.|create' }],
  },
  {
    name: 'write-returned-promise-all',
    rule,
    message: prisma,
    at: 'return Promise.all(names.map((name) => |addUser',
    source:
      'async function addUser(name: string) {\n  await prisma.user.create({ data: { name } });\n}\n\nexport async function run(names: string[]) {\n  return Promise.all(names.map((name) => addUser(name)));\n}\n',
    related: [{ at: 'prisma.user.|create' }],
  },
  {
    name: 'write-loop-typeorm-save',
    rule,
    message: typeorm,
    at: 'await this.|addUser',
    source: service(
      '  async addUser(name: string, team: Team) {\n    const row = this.users.create({ name, team });\n    await this.users.save(row);\n  }\n\n  async run(names: string[], team: Team) {\n    for (const name of names) {\n      await this.addUser(name, team);\n    }\n  }',
      typeormImport,
    ),
    related: [{ at: 'this.users.|save' }],
  },
  {
    name: 'write-insert-catch',
    rule,
    message: typeorm,
    at: 'await this.|addUser',
    source: service(
      '  private async addUser(name: string) {\n    await this.users.insert({ name }).catch(() => undefined);\n  }\n\n  async run(names: Set<string>) {\n    for (const name of names) await this.addUser(name);\n  }',
      typeormImport,
    ),
    related: [{ at: 'this.users.|insert' }],
  },
  {
    name: 'write-existing-variant',
    rule,
    message: typeorm,
    at: 'await this.|addUser',
    source: service(
      '  async addUser(name: string) {\n    await this.users.insert({ name });\n  }\n\n  async addAll(list: string[]) {\n    if (!list.length) return;\n    await this.users.insert(list.map((entry) => ({ name: entry })));\n  }\n\n  async run(names: string[]) {\n    for (const name of names) await this.addUser(name);\n  }',
      typeormImport,
    ),
    related: [{ at: 'this.users.|insert({ name })' }],
  },
  {
    // The first equivalent sibling has no plain name, so a new one is added even though a later one matches.
    name: 'write-unnamed-variant-first',
    rule,
    message: typeorm,
    at: 'await this.|addUser',
    source: service(
      "  async addUser(name: string) {\n    await this.users.insert({ name });\n  }\n\n  async 'add-all'(list: string[]) {\n    await this.users.insert(list.map((name) => ({ name })));\n  }\n\n  async addAll(list: string[]) {\n    await this.users.insert(list.map((name) => ({ name })));\n  }\n\n  async run(names: string[]) {\n    for (const name of names) await this.addUser(name);\n  }",
      typeormImport,
    ),
    related: [{ at: 'this.users.|insert({ name })' }],
  },
  // Reads.
  {
    name: 'read-select-names',
    rule,
    message: typeorm,
    at: 'await this.|findUser',
    source: service(
      "  async findUser(id: string): Promise<User | null> {\n    return this.users.findOne({ where: { id }, select: ['name'] });\n  }\n\n  async run(ids: string[]) {\n    for (const id of ids) {\n      const user = await this.findUser(id);\n      use(user);\n    }\n  }",
      typeormImport,
    ),
    related: [{ at: 'this.users.|findOne' }],
  },
  {
    // One name of the list is not a literal, so whether the key is selected cannot be told.
    name: 'read-select-mixed',
    rule,
    message: typeorm,
    at: 'await this.|findUser',
    source: service(
      "  async findUser(id: string) {\n    return this.users.findOne({ where: { id }, select: ['id', NAME] });\n  }\n\n  async run(ids: string[]) {\n    for (const id of ids) {\n      const user = await this.findUser(id);\n      use(user);\n    }\n  }",
      typeormImport,
    ),
    related: [{ at: 'this.users.|findOne' }],
  },
  {
    name: 'read-non-ascii-key',
    rule,
    message: prisma,
    at: 'await |findUser',
    source:
      'async function findUser(état: string) {\n  return prisma.user.findMany({ where: { état } });\n}\n\nexport async function run(keys: string[]) {\n  return Promise.all(keys.map(async (key) => key));\n}\n\nexport async function each(keys: string[]) {\n  for (const key of keys) {\n    const users = await findUser(key);\n    use(users);\n  }\n}\n',
    related: [{ at: 'prisma.user.|findMany' }],
  },
  {
    name: 'read-list-with-tail',
    rule,
    message: prisma,
    at: 'return Promise.all(ids.map((id) => |findPosts',
    source:
      "async function findPosts(id: number, live: boolean) {\n  const posts = await prisma.post.findMany({ where: { authorId: id, live }, orderBy: { id: 'asc' } });\n  return posts.map((post) => post.title);\n}\n\nexport async function run(ids: number[]) {\n  return Promise.all(ids.map((id) => findPosts(id, true)));\n}\n",
    related: [{ at: 'prisma.post.|findMany' }],
  },
  {
    name: 'read-cross-file',
    rule,
    message: typeorm,
    at: 'await |findUser',
    source:
      "import { findUser } from './users.js';\n\nexport async function run(ids: string[]) {\n  outer: for (const id of ids) {\n    const user = await findUser(id);\n    if (!user) continue outer;\n    use(user);\n  }\n}\n",
    files: {
      'users.ts':
        "import { Repository } from 'typeorm';\n\nexport async function findUser(id: string) {\n  return repo.findOneBy({ id });\n}\n",
    },
    related: [{ file: 'users.ts', at: 'repo.|findOneBy' }],
  },
  // JSDoc in a JavaScript file adds nothing to TypeScript's tree.
  {
    name: 'jsdoc-private-method',
    rule,
    file: 'a.js',
    message: prisma,
    at: 'await this.|findUser',
    source: service(
      '  /**\n   * @private\n   * @param {string} id\n   */\n  async findUser(id) {\n    return this.prisma.user.findUnique({ where: { id } });\n  }\n\n  async run(ids) {\n    for (const id of ids) {\n      const user = await this.findUser(id);\n      use(user);\n    }\n  }',
    ),
    related: [{ at: 'this.prisma.user.|findUnique' }],
  },
  {
    name: 'jsdoc-array-collection',
    rule,
    file: 'a.js',
    message: prisma,
    at: 'await |findUser',
    source:
      'async function findUser(id) {\n  return prisma.user.findUnique({ where: { id } });\n}\n\n/** @param {string[]} ids */\nexport async function run(ids) {\n  for (const id of ids) {\n    const user = await findUser(id);\n    use(user);\n  }\n}\n',
    related: [{ at: 'prisma.user.|findUnique' }],
  },
  {
    name: 'jsdoc-cast-return',
    rule,
    file: 'a.js',
    message: prisma,
    at: 'await |findUser',
    source:
      'async function findUser(id) {\n  return /** @type {any} */ (prisma.user.findUnique({ where: { id } }));\n}\n\nexport async function run(ids) {\n  for (const id of /** @type {string[]} */ (ids)) {\n    const user = /** @type {any} */ (await findUser(id));\n    use(user);\n  }\n}\n',
    related: [{ at: 'prisma.user.|findUnique' }],
  },
  {
    name: 'jsdoc-variant-types',
    rule,
    file: 'a.js',
    message: prisma,
    at: 'await |addUser',
    source:
      '/** @param {string} name */\nasync function addUser(name) {\n  await prisma.user.create({ data: { name } });\n}\n\nasync function addAll(names) {\n  await prisma.user.createMany({ data: names.map((name) => ({ name })) });\n}\n\nexport async function run(names) {\n  for (const name of names) {\n    await addUser(name);\n  }\n}\n',
    related: [{ at: 'prisma.user.|create({' }],
  },
  // The fallback for cache commands.
  {
    name: 'concurrent-cache',
    rule,
    message: redis,
    at: 'await |dropCache',
    source:
      'async function dropCache(id: string) {\n  await redis.del(id);\n}\n\nexport async function run(ids: string[]) {\n  for (const id of ids) {\n    await dropCache(id);\n  }\n}\n',
    related: [{ at: 'redis.|del', message: '`redis.del` can run here.' }],
  },
  {
    name: 'concurrent-cache-transaction',
    rule,
    message: redis,
    at: 'await |dropCache',
    source:
      'async function dropCache(id: string) {\n  await redis.del(id);\n}\n\nexport async function run(ids: string[]) {\n  await db.transaction(async () => {\n    for (const id of ids) {\n      await dropCache(id);\n    }\n  });\n}\n',
    related: [{ at: 'redis.|del', message: '`redis.del` can run here.' }],
  },
];
