// The generic fix examples a report attaches to findings without a site fix, as the real lookup functions return
// them. `resolved` holds the example of every rule and editor language for an empty message. The few performance
// examples built from the message are recorded once per branch, with a placeholder where text from the message is
// spliced in; the Go side picks the branch and substitutes the text back.
import { compareCodeUnits } from '../common.mjs';
import fixedTables from './fixed-tables.json' with { type: 'json' };

const methodPlaceholder = 'Lwmethodplaceholder';
const selectPlaceholder = 'select: { lwSelectPlaceholder }';

export default async function examples({ importLib }) {
  const performance = await importLib('editor/performance-examples.js', [
    'examples',
    'polyglot',
    'ormBatchReads',
    'mongooseIndexExamples',
  ]);
  const { standaloneExamples } = await importLib('editor/standalone-performance-examples.js');
  const reliability = await importLib('editor/reliability-examples.js', ['examples', 'polyglot']);
  const security = await importLib('editor/security-examples.js', ['examples']);
  const accessibility = await importLib('editor/accessibility-examples.js', ['examples']);
  const { exampleLanguages } = await importLib('shared/reporting/finding-text.js', ['exampleLanguages']);

  const ormOwners = Object.keys(performance.ormBatchReads);
  const probes = {
    'typeorm-existence-materialization': { exists: '', existsBy: 'Repository.existsBy()' },
    'typeorm-wide-projection': { default: '', select: `Consider ${selectPlaceholder} to avoid` },
    'numeric-sort-for-extreme': { minimum: '', maximum: 'maximum' },
    'promise-combinator-serial-await': { all: '', allSettled: 'allSettled' },
    'rebuild-lookup-in-loop': { set: '', map: 'this Map' },
    'pool-created-per-request-or-item': {
      PrismaClient: 'PrismaClient',
      MongoClient: 'MongoClient',
      createClient: 'createClient',
    },
    'prisma-query-in-loop': Object.fromEntries(
      ['create', 'update', 'delete', 'upsert'].map((op) => [op, `Prisma ${op}()`]),
    ),
    'node-sync-fs-in-async': Object.fromEntries(
      [
        'readFile',
        'exists',
        'writeFile',
        'appendFile',
        'copyFile',
        'mkdir',
        'readdir',
        'rename',
        'stat',
        'unlink',
        'glob',
        'mkdtempDisposable',
        methodPlaceholder,
      ].map((method) => [method, `fs.${method}Sync`]),
    ),
    'orm-query-in-loop': Object.fromEntries(ormOwners.map((owner) => [owner, owner])),
    'orm-count-materialization': {
      countBy: 'Repository.countBy',
      count: 'Repository.count',
      countDocuments: 'Model.countDocuments',
      modelCount: 'Model.count()',
      default: '',
    },
  };
  const messageExamples = {};
  for (const languageId of ['javascript', 'javascriptreact', 'typescript', 'typescriptreact']) {
    for (const [ruleId, branches] of Object.entries(probes)) {
      for (const [branch, message] of Object.entries(branches)) {
        const example = performance.exampleFor(ruleId, languageId, message);
        if (example) messageExamples[`${languageId}|${ruleId}|${branch}`] = example;
      }
    }
  }

  const ruleIds = new Set([
    ...Object.keys(performance.examples),
    ...Object.keys(performance.polyglot),
    ...Object.keys(performance.mongooseIndexExamples),
    ...Object.keys(standaloneExamples),
    ...Object.keys(reliability.examples),
    ...Object.keys(reliability.polyglot),
    ...Object.keys(security.examples),
    ...Object.keys(accessibility.examples),
    ...Object.keys(probes),
    // An example without a message branch of its own lives only in the lookup's switch.
    'typeorm-transaction-in-loop',
    'csharp-ef-from-sql-raw',
  ]);
  const languageIds = [...new Set(Object.values(exampleLanguages))];
  const resolved = {};
  for (const ruleId of [...ruleIds].sort(compareCodeUnits)) {
    for (const languageId of languageIds) {
      const example =
        reliability.exampleFor(ruleId, languageId, '') ??
        security.exampleFor(ruleId, languageId) ??
        accessibility.exampleFor(ruleId, languageId);
      if (example) resolved[`${languageId}|${ruleId}`] = example;
    }
  }
  // Languages share most examples, so each distinct one is stored once and the lookups hold its index.
  const distinct = [];
  const indexOf = new Map();
  const intern = (table) =>
    Object.fromEntries(
      Object.entries(table).map(([key, example]) => {
        const text = JSON.stringify(example);
        if (!indexOf.has(text)) indexOf.set(text, distinct.push(example) - 1);
        return [key, indexOf.get(text)];
      }),
    );
  return {
    exampleLanguages,
    methodPlaceholder,
    selectPlaceholder,
    ormOwners,
    resolved: intern(resolved),
    messageExamples: intern(messageExamples),
    distinct,
    mongooseIndexExamples: performance.mongooseIndexExamples,
    reliabilityRules: Object.keys(reliability.examples),
    maintainability: fixedTables.examples.maintainability,
  };
}
