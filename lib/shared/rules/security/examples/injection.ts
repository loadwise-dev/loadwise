// Rule id -> [code, note]: a fix example of at most six lines that parses as JavaScript.
import type { RuleExamples } from '../../../../security/types/rule-example.js';

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const examples: RuleExamples = {
  'code-injection': [
    "const operations = { sum: (a, b) => a + b, max: Math.max };\nconst operation = operations[req.body.operation];\nif (!operation) throw new BadRequestException('Unknown operation');",
    'Map input to a fixed set of functions, or parse it as data, instead of evaluating it.',
  ],
  'command-injection': [
    "await execFile('convert', [file, 'out.png']);",
    'Without a shell, each array element reaches the program as one argument, so metacharacters stay literal.',
  ],
  'drizzle-sql-raw-dynamic': [
    'const SORT_COLUMNS = { name: users.name, created: users.createdAt };\nconst rows = await db.select().from(users).orderBy(SORT_COLUMNS[sort] ?? users.createdAt);',
    'Use the `sql` tag for values and choose columns from a fixed map; keep `sql.raw` for constant text.',
  ],
  'escape-replace-incomplete': [
    "const cell = text.replaceAll('\\\\', '\\\\\\\\').replaceAll('|', '\\\\|');",
    'Escape every match, and escape backslashes before any delimiter you escape with a backslash.',
  ],
  'insecure-deserialization': [
    'const profile = ProfileSchema.parse(JSON.parse(req.cookies.profile));',
    'Parse the input as data and validate it with a schema; never revive functions from client text.',
  ],
  'knex-raw-dynamic-text': [
    "const rows = await knex('users').whereRaw('lower(email) = ?', [email]).orderByRaw('?? desc', [column]);",
    'Bind values with `?` and identifiers with `??`; choose identifiers from an allowlist.',
  ],
  'kysely-sql-raw-dynamic': [
    "const SORT_COLUMNS = { name: 'name', created: 'created_at' };\nconst column = Object.hasOwn(SORT_COLUMNS, sort) ? SORT_COLUMNS[sort] : 'created_at';\nconst rows = await db.selectFrom('users').selectAll().where('email', '=', email).orderBy(column).execute();",
    'Bind values through the builder or the `sql` tag and choose names from a fixed map; keep `sql.raw` for constant text.',
  ],
  'ldap-filter-injection': [
    "const filter = `(uid=${escapeFilterValue(req.query.uid)})`;\nconst { searchEntries } = await client.search(baseDn, { scope: 'sub', filter });",
    'Escape each interpolated value for an LDAP filter (RFC 4515) or build the filter with the library helper.',
  ],
  'mikro-orm-dynamic-query-text': [
    "const rows = await em.execute('SELECT id FROM users WHERE email = ?', [email]);",
    'Pass values as `?` parameters or use the `sql` tag; choose table and column names from a fixed allowlist.',
  ],
  'mysql-dynamic-query-text': [
    "const [rows] = await pool.execute('SELECT id FROM users WHERE email = ?', [email]);",
    'Pass values as placeholders; choose table and column names from a fixed allowlist.',
  ],
  'mysql-object-placeholder-injection': [
    "const [rows] = await pool.query('SELECT id FROM users WHERE email = ?', [String(req.body.email)]);",
    'A string binds as one escaped value, so an object such as `{ "email": 1 }` cannot become a `email = 1` comparison. Validating the body with a schema also works.',
  ],
  'nosql-operator-injection': [
    'const user = await User.findOne({ email: { $eq: req.body.email } });',
    '`$eq` matches the value literally, so an object such as `{ "$ne": null }` cannot change the query. Validating the body with a schema also works.',
  ],
  'prisma-operator-injection': [
    'const user = await prisma.user.findFirst({ where: { resetToken: { equals: String(req.body.token) } } });',
    'A string compares literally, so an object such as `{ "not": "" }` cannot become a filter. Validating the body with a schema also works.',
  ],
  'prisma-raw-unsafe-dynamic': [
    'const users = await prisma.$queryRaw`SELECT id FROM "User" WHERE email = ${email}`;',
    'The tagged template binds each value. For dynamic identifiers, use `Prisma.sql` fragments chosen from an allowlist.',
  ],
  'regex-catastrophic-backtracking': [
    'if (/^\\w+(\\s\\w+)*$/.test(req.body.name.slice(0, 100))) accept();',
    'Match each part of the text one way only, and cut the input to a fixed length before matching.',
  ],
  'regex-from-input': [
    "const escaped = term.replace(/[.*+?^${}()|[\\]\\\\]/g, '\\\\$&');\nconst pattern = new RegExp(escaped, 'i');",
    'Escape the input so it matches literally, or compare strings without a pattern.',
  ],
  'request-selected-executable': [
    "const programs = new Map([['summary', '/opt/tools/report-summary'], ['status', '/opt/tools/report-status']]);\nconst executable = programs.get(req.query.report);\nif (!executable) throw new Error('Unknown report');\nspawn(executable, [], { shell: false });",
    'Map request choices to approved executable paths and reject unknown choices before launching a process.',
  ],
  'sequelize-dynamic-query-text': [
    "const rows = await sequelize.query('SELECT id FROM users WHERE email = :email', {\n  replacements: { email },\n  type: QueryTypes.SELECT,\n});",
    'Pass values as `replacements` or `bind`; keep the SQL text constant.',
  ],
  'sqlite-dynamic-query-text': [
    "const user = db.prepare('SELECT id FROM users WHERE email = ?').get(email);",
    'Keep the SQL text constant and pass values separately: to the statement with better-sqlite3 or `node:sqlite`, or after the text with sqlite3 (`db.get(text, [email], callback)`); choose identifiers from a fixed allowlist.',
  ],
  'template-injection': [
    'const html = ejs.render(INVOICE_TEMPLATE, { name: req.body.name });',
    'Keep the template fixed and pass request data only in the data object.',
  ],
  'typeorm-dynamic-query-text': [
    "const users = await repo.createQueryBuilder('user')\n  .where('user.email = :email', { email })\n  .orderBy(SORT_COLUMNS[sort] ?? 'user.createdAt')\n  .getMany();",
    'Bind values as `:name` parameters and choose columns and directions from a fixed map.',
  ],
  'xpath-injection': [
    "const users = xpath.parse('//user[name=$name]').select({ node: doc, variables: { name: req.query.name } });",
    'Pass request values as XPath variables so they are compared as strings, never parsed as expression text.',
  ],
};

export default examples;
