// Generic fix examples for security rules. Each group keeps its own [code, note] entries in
// lib/security/examples.
import movedExamples from '../shared/rules/security/examples/moved.js';
import injectionExamples from '../shared/rules/security/examples/injection.js';
import requestForgeryExamples from '../shared/rules/security/examples/request-forgery.js';
import authCryptoExamples from '../shared/rules/security/examples/auth-crypto.js';
import exposureExamples from '../shared/rules/security/examples/exposure.js';
import depsExamples from '../shared/rules/security/examples/deps.js';
import fileExamples from '../shared/rules/security/examples/files.js';
import type { FixExample } from './types/fix-example.js';

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const phase5Examples: Record<string, readonly string[]> = {
  'express-cookie-auth-missing-csrf': [
    "app.use(cookieParser());\napp.use(doubleCsrfProtection);\napp.post('/transfer', (req, res) => res.send('ok'));",
    'Enable CSRF middleware or `sameSite: "strict"` cookies for state-changing routes using cookie auth.',
  ],
  'graphql-batching-unbounded': [
    'const server = new ApolloServer({\n  typeDefs,\n  resolvers,\n  allowBatchedHttpRequests: true,\n  validationRules: [depthLimit(5)],\n});',
    'Enforce a batch size, query depth, or complexity limit whenever GraphQL batching is enabled.',
  ],
  'jwt-weak-secret-literal': [
    "const secret = process.env.JWT_SECRET;\nif (!secret) throw new Error('Missing JWT_SECRET');\nconst token = jwt.sign({ sub: userId }, secret, { expiresIn: '15m' });",
    'Load a high-entropy >= 256-bit secret from environment or KMS instead of a weak literal.',
  ],
  'knex-scope-unverified': [
    "const invoices = await db('invoice')\n  .where({ organization_id: requireOrg() })\n  .select('id', 'total');",
    'Use the scoped column and the authorization helper named by the Knex policy.',
  ],
  'kysely-scope-unverified': [
    "const invoices = await db.selectFrom('invoice')\n  .where('organizationId', '=', requireOrg())\n  .selectAll()\n  .execute();",
    'Use the scoped field and the authorization helper named by the Kysely policy.',
  ],
  'mikro-orm-scope-unverified': [
    'const invoices = await em.find(Invoice, {\n  organizationId: requireOrg(),\n});',
    'Use the scoped property and the authorization helper named by the MikroORM policy.',
  ],
  'mongodb-scope-unverified': [
    "const invoices = await db.collection('invoices')\n  .find({ organizationId: requireOrg() })\n  .toArray();",
    'Use the scoped field and the authorization helper named by the MongoDB policy.',
  ],
  'mongoose-scope-unverified': [
    'const invoices = await Invoice.find({\n  organizationId: requireOrg(),\n}).lean();',
    'Use the scoped path and the authorization helper named by the Mongoose policy.',
  ],
  'sequelize-scope-unverified': [
    'const invoices = await Invoice.findAll({\n  where: { organizationId: requireOrg() },\n});',
    'Use the scoped attribute and the authorization helper named by the Sequelize policy.',
  ],
  'server-action-missing-auth': [
    "'use server';\nexport async function deleteAccount(id: string) {\n  const session = await auth();\n  if (!session) throw new Error('Unauthorized');\n  await db.user.delete({ where: { id } });\n}",
    'Verify the caller session before mutating state in a Server Action.',
  ],
  'ssrf-redirect-bypass': [
    "if (!isAllowedUrl(targetUrl)) throw new Error('Blocked');\nconst res = await fetch(targetUrl, { redirect: 'error' });",
    'Disable automatic HTTP redirects (`redirect: "error"` or `"manual"`) on dynamic outbound requests.',
  ],
  'typeorm-scope-unverified': [
    'const invoices = await invoiceRepository.find({\n  where: { organizationId: requireOrg() },\n});',
    'Use the scoped property and the authorization helper named by the TypeORM policy.',
  ],
  'vm-sandbox-escape': [
    "import ivm from 'isolated-vm';\nconst isolate = new ivm.Isolate({ memoryLimit: 32 });\nconst result = await isolate.compileScript(code).then((s) => s.run(isolate.createContextSync()));",
    'Replace `node:vm` / `vm2` with `isolated-vm` or an OS-level sandbox for untrusted code.',
  ],
};

const examples: Record<string, readonly string[]> = {
  ...movedExamples,
  ...injectionExamples,
  ...requestForgeryExamples,
  ...authCryptoExamples,
  ...exposureExamples,
  ...depsExamples,
  ...fileExamples,
  ...phase5Examples,
};

function exampleFor(ruleId: string, languageId: string): FixExample | undefined {
  if (ruleId === 'csharp-ef-from-sql-raw' && languageId === 'csharp')
    return {
      language: 'csharp',
      code: 'var orders = db.Orders.FromSqlInterpolated(\n    $"SELECT * FROM Orders WHERE CustomerId = {customerId}");',
      note: 'Review before changing the query. Interpolation in this API binds values. Keep SQL identifiers fixed or choose them from a trusted allowlist.',
    };
  if (!Object.hasOwn(examples, ruleId)) return;
  if (!['javascript', 'javascriptreact', 'typescript', 'typescriptreact'].includes(languageId)) return;
  const [code, note] = examples[ruleId];
  return { language: languageId.startsWith('typescript') ? 'typescript' : 'javascript', code, note };
}

export { exampleFor };
