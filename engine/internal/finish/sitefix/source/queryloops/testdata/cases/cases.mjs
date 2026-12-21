const prisma = 'prisma-query-in-loop';
const orm = 'orm-query-in-loop';
const redis = 'redis-command-in-loop';
const drizzle = 'drizzle-query-in-loop';
const send = 'notification-send-in-loop';
const inFunction = (parameters, body, head = '') =>
  `${head}export async function run(${parameters}) {\n${body
    .split('\n')
    .map((line) => (line ? `  ${line}` : line))
    .join('\n')}\n}\n`;
const typeormHead = "import { Repository } from 'typeorm';\n";
const drizzleHead = "import { eq } from 'drizzle-orm';\n";
const sequelizeHead = "import { Model } from 'sequelize';\n";

export default [
  // An array pattern can skip elements.
  {
    name: 'array-hole-values',
    rule: prisma,
    at: 'user.|findUnique',
    source: inFunction(
      'entries: Map<string, string>',
      'for (const [, id] of entries.entries()) {\n  const user = await prisma.user.findUnique({ where: { id } });\n  use(user);\n}',
    ),
  },
  {
    name: 'array-pair-index',
    rule: prisma,
    at: 'user.|findUnique',
    source: inFunction(
      'ids: string[]',
      'for (const [index, id] of ids.entries()) {\n  const user = await prisma.user.findUnique({ where: { id } });\n  use(user, index);\n}',
    ),
  },
  {
    name: 'array-pattern-default',
    rule: prisma,
    at: 'user.|findUnique',
    source: inFunction(
      'pairs: [string, string][]',
      "for (const [kind, id = 'x'] of pairs) {\n  const user = await prisma.user.findUnique({ where: { id } });\n  use(user, kind);\n}",
    ),
  },
  // TypeScript's tree has no JSDoc types or casts in a JavaScript file.
  {
    name: 'jsdoc-array-parameter',
    rule: prisma,
    file: 'a.js',
    at: 'user.|findUnique',
    source: `/** @param {string[]} ids */\n${inFunction('ids', 'for (const id of ids) {\n  const user = await prisma.user.findUnique({ where: { id } });\n  use(user);\n}')}`,
  },
  {
    name: 'jsdoc-iterable-parameter',
    rule: prisma,
    file: 'a.js',
    at: 'user.|findUnique',
    source: `/** @param {Iterable<string>} ids */\n${inFunction('ids', 'for (const id of ids) {\n  const user = await prisma.user.findUnique({ where: { id } });\n  use(user);\n}')}`,
  },
  {
    name: 'jsdoc-cast-collection',
    rule: prisma,
    file: 'a.js',
    at: 'user.|findUnique',
    source: inFunction(
      'ids',
      'for (const id of /** @type {string[]} */ (ids)) {\n  const user = await prisma.user.findUnique({ where: { id } });\n  use(user);\n}',
    ),
  },
  {
    name: 'jsdoc-cast-initializer',
    rule: prisma,
    file: 'a.js',
    at: 'user.|findUnique',
    source: inFunction(
      'input',
      'const ids = /** @type {string[]} */ (input.map(String));\nfor (const id of ids) {\n  const user = await prisma.user.findUnique({ where: { id } });\n  use(user);\n}',
    ),
  },
  {
    name: 'jsdoc-cast-read',
    rule: prisma,
    file: 'a.js',
    at: 'user.|findUnique',
    source: inFunction(
      'ids',
      'for (const id of ids) {\n  const user = /** @type {any} */ (await prisma.user.findUnique({ where: { id } }));\n  use(user);\n}',
    ),
  },
  {
    name: 'jsdoc-cast-key',
    rule: prisma,
    file: 'a.js',
    at: 'user.|findUnique',
    source: inFunction(
      'items',
      'for (const item of items) {\n  const user = await prisma.user.findUnique({ where: { id: /** @type {string} */ (item.id) } });\n  use(user);\n}',
    ),
  },
  {
    name: 'jsdoc-cast-count',
    rule: 'prisma-count-materialization',
    file: 'a.js',
    at: 'user.|findMany',
    source: inFunction('', 'return /** @type {any[]} */ (await prisma.user.findMany()).length;'),
  },
  {
    name: 'jsdoc-cast-filter',
    rule: 'prisma-filter-materialization',
    file: 'a.js',
    at: '.|filter',
    source: inFunction('', 'return (/** @type {any[]} */ (await prisma.user.findMany())).filter((user) => user.age === 3);'),
  },
  {
    name: 'jsdoc-cast-data',
    rule: prisma,
    file: 'a.js',
    at: 'user.|create',
    source: inFunction(
      'items',
      'for (const item of items) {\n  await prisma.user.create({ data: { name: /** @type {string} */ (item.name) } });\n}',
    ),
  },
  // Prisma modes.
  {
    name: 'prisma-count',
    rule: prisma,
    at: 'post.|count',
    source: inFunction(
      'users: User[]',
      'for (const user of users) {\n  const total = await prisma.post.count({ where: { authorId: user.id, live: true } });\n  use(total);\n}',
    ),
  },
  {
    name: 'prisma-aggregate',
    rule: prisma,
    at: 'post.|aggregate',
    source: inFunction(
      'users: User[]',
      'for (const user of users) {\n  const total = await prisma.post.aggregate({ where: { authorId: user.id }, _sum: { views: true }, _count: { id: true } });\n  use(total);\n}',
    ),
  },
  {
    name: 'prisma-list-select',
    rule: prisma,
    at: 'post.|findMany',
    source: inFunction(
      'users: User[]',
      "for (const user of users) {\n  const posts = await prisma.post.findMany({ where: { authorId: user.key }, select: { title: true }, orderBy: { id: 'asc' } });\n  use(posts);\n}",
    ),
  },
  {
    name: 'prisma-guarded',
    rule: prisma,
    at: 'post.|findFirst',
    source: inFunction(
      'users: User[]',
      'for (const user of users) {\n  if (!user.team) continue;\n  const post = await prisma.post.findFirst({ where: { slug: user.team.lead.slug } });\n  await audit.write(post);\n}',
    ),
  },
  {
    name: 'prisma-inlined-local',
    rule: prisma,
    at: 'post.|findUnique',
    source: inFunction(
      'users: User[]',
      "for (const user of users) {\n  const slug = user.name + '-x';\n  const post = await prisma.post.findUnique({ where: { slug } });\n  use(post);\n}",
    ),
  },
  {
    name: 'prisma-update-transaction',
    rule: prisma,
    at: 'post.|update',
    source: inFunction(
      'users: User[]',
      'for (const user of users) {\n  await prisma.post.update({ where: { id: user.id }, data: { name: user.name } });\n}',
    ),
  },
  {
    name: 'prisma-long-update',
    rule: prisma,
    at: 'post.|update',
    source: inFunction(
      'users: User[]',
      'for (const user of users) {\n  await prisma.post.update({\n    where: { id: user.id },\n    data: {\n      name: user.name,\n      age: user.age,\n    },\n  });\n}',
    ),
  },
  {
    name: 'prisma-create-map',
    rule: prisma,
    at: 'post.|create',
    source: inFunction(
      'users: User[]',
      'await Promise.all(users.map((user) => prisma.post.create({ data: { name: user.name } })));',
    ),
  },
  {
    name: 'prisma-top-k',
    rule: 'prisma-top-k-materialization',
    at: '.|sort',
    source: inFunction(
      '',
      "return (await prisma.post.findMany({ where: { live: true }, orderBy: [{ id: 'asc' }] })).sort((a, b) => b.score - a.score).slice(0, 1_0);",
    ),
  },
  {
    name: 'prisma-first-null-safe',
    rule: 'prisma-first-materialization',
    at: 'post.|findMany',
    source: inFunction('', 'const post = (await prisma.post.findMany({ where: { live: true } }))[0];\nif (!post) return;\nreturn post.title;'),
  },
  {
    name: 'jsdoc-satisfies-first',
    rule: 'prisma-first-materialization',
    file: 'a.js',
    at: 'post.|findMany',
    source: 'export async function run() {\n  /** @satisfies {object} */\n  const post = (await prisma.post.findMany())[0];\n  if (!post) return;\n  return post.title;\n}\n',
  },
  {
    name: 'jsdoc-satisfies-count',
    rule: 'prisma-count-materialization',
    file: 'a.js',
    at: 'post.|findMany',
    source: 'export async function run() {\n  /** @satisfies {number} */\n  const total = (await prisma.post.findMany()).length;\n  return total;\n}\n',
  },
  {
    name: 'jsdoc-typed-return-create',
    rule: 'prisma-query-in-loop',
    file: 'a.js',
    at: 'user.|create',
    source: 'export async function run(names) {\n  await Promise.all(names.map((name) => {\n    /** @type {any} */\n    return prisma.user.create({ data: { name } });\n  }));\n}\n',
  },
  // pg and redis.
  {
    name: 'pg-aliased-rows',
    rule: 'pg-query-in-loop',
    at: 'pool.|query',
    source: inFunction(
      'users: User[]',
      "for (const user of users) {\n  const { rows: orders } = await pool.query('SELECT id, o_items.User_Id FROM public.o_items WHERE User_Id = $1', [user.id]);\n  use(orders);\n}",
    ),
  },
  {
    name: 'pg-non-ascii',
    rule: 'pg-count-materialization',
    at: 'rows.|length',
    source: inFunction('', "const label = 'é😀'; const total = (await pool.query('SELECT id, naïve FROM café WHERE x = 1')).rows.length;\nreturn total + label;"),
  },
  {
    name: 'redis-get',
    rule: redis,
    message: 'use `client.mget(...)`',
    at: 'client.|get',
    source: inFunction(
      'items: Item[]',
      'for (const item of items) {\n  const key = `user:${item.id}`;\n  const hit = await client.get(key);\n  use(hit);\n}',
    ),
  },
  {
    name: 'redis-del-all',
    rule: redis,
    message: 'use `client.del(...keys)`',
    at: 'client.|del',
    source: inFunction('ids: string[]', 'await Promise.all(ids.map((id) => client.del(`user:${id}`)));'),
  },
  {
    name: 'redis-set-pipeline',
    rule: redis,
    message: 'use `client.pipeline()`',
    at: 'client.|set',
    source: inFunction('ids: string[]', 'await Promise.all(ids.map((id) => client.set(id, "1", \'EX\', 60)));'),
  },
  // Drizzle.
  {
    name: 'drizzle-select',
    rule: drizzle,
    at: '.|where',
    source: inFunction(
      'items: Item[]',
      'for (const item of items) {\n  const rows = await db.select().from(users).where(eq(users.teamId, item.teamId));\n  use(rows);\n}',
      drizzleHead,
    ),
  },
  {
    name: 'drizzle-first',
    rule: drizzle,
    at: '.|findFirst',
    source: inFunction(
      'items: Item[]',
      'for (const item of items) {\n  const row = await db.query.users.findFirst({ where: eq(users.email, item.email), with: { team: true } });\n  use(row);\n}',
      drizzleHead,
    ),
  },
  // Mongoose and Sequelize.
  {
    name: 'mongoose-lean',
    rule: orm,
    message: 'Mongoose `User.findOne()` runs per item',
    at: '.|lean',
    source: inFunction(
      'items: Item[]',
      'for (const item of items) {\n  const user = await UserModel.findOne({ email: item.email }).lean();\n  use(user);\n}',
    ),
  },
  {
    name: 'mongoose-find-by-id',
    rule: orm,
    message: 'Mongoose `User.findById()` runs per item',
    at: 'Bus.|findById',
    source: inFunction('items: Item[]', 'for (const item of items) {\n  const user = await models.Bus.findById(item.id);\n  use(user);\n}'),
  },
  {
    name: 'mongoose-non-ascii-model',
    rule: orm,
    message: 'Mongoose `Élève.findById()` runs per item',
    at: 'Élève.|findById',
    source: inFunction('items: Item[]', 'for (const item of items) {\n  const user = await Élève.findById(item.id);\n  use(user);\n}'),
  },
  {
    name: 'sequelize-find-one',
    rule: orm,
    message: 'Sequelize.findOne runs per item',
    at: 'User.|findOne',
    source: inFunction(
      'items: Item[]',
      'for (const item of items) {\n  const user = await User.findOne({ where: { email: item.email }, raw: true });\n  use(user);\n}',
      sequelizeHead,
    ),
  },
  {
    name: 'sequelize-find-all',
    rule: orm,
    message: 'Sequelize.findAll runs per item',
    at: 'User.|findAll',
    source: inFunction(
      'items: Item[]',
      "for (const item of items) {\n  const list = await User.findAll({ where: { teamId: item.id }, order: [['id', 'ASC']] });\n  use(list);\n}",
      sequelizeHead,
    ),
  },
  // TypeORM.
  ...['find', 'findOne', 'exists', 'count'].map((method) => ({
    name: `typeorm-${method}`,
    rule: orm,
    message: `TypeORM.${method} runs per item`,
    at: `userRepository.|${method}`,
    source: inFunction(
      'items: Item[]',
      `for (const item of items) {\n  const result = await userRepository.${method}({ where: { teamId: item.teamId } });\n  use(result);\n}`,
      typeormHead,
    ),
  })),
  {
    name: 'typeorm-promise-all',
    rule: orm,
    message: 'TypeORM.findOneBy runs per item',
    at: 'repo.|findOneBy',
    source: inFunction('ids: string[]', 'const users = await Promise.all(ids.map((id) => repo.findOneBy({ id })));\nreturn users;', typeormHead),
  },
  // Senders.
  {
    name: 'send-firebase',
    rule: send,
    message: 'sends one firebase-admin messaging message per item, so',
    at: 'messaging.|send',
    source: inFunction('tokens: string[]', "for (const token of tokens) {\n  await messaging.send({ token, data: { a: '1' } });\n}"),
  },
  {
    name: 'send-expo',
    rule: send,
    message: 'sends one expo-server-sdk message per item, so',
    at: 'expo.|sendPushNotificationsAsync',
    source: inFunction('users: Set<User>', "for (const user of users) {\n  await expo.sendPushNotificationsAsync([{ to: user.token, body: 'x' }]);\n}"),
  },
];
