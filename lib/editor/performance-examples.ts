import { standaloneExamples } from './standalone-performance-examples.js';
import { readRuleData } from '../shared/rule-data.js';
import type { FixExample } from './types/fix-example.js';

type ExampleEntry = readonly [code: string, note?: string, language?: string];

interface PerformanceData {
  examples: Record<string, ExampleEntry>;
  polyglot: Record<string, readonly [language: string, code: string, note: string]>;
  ormBatchReads: Record<string, string>;
  prismaWrites: Record<string, ExampleEntry>;
  mongooseIndexExamples: Record<string, FixExample>;
  templates: {
    fileSystem: {
      exists: ExampleEntry;
      glob: ExampleEntry;
      mkdtempDisposable: ExampleEntry;
      common: ExampleEntry;
      fallback: ExampleEntry;
      commonArguments: Record<string, string>;
      resultMethods: string[];
    };
    ormQueryInLoop: { note: string; inline: string };
    ormCount: Record<'countBy' | 'count' | 'countDocuments' | 'modelCount' | 'default', ExampleEntry>;
    pool: { note: string; clients: Record<string, string> };
    typeormExistence: { exists: string; existsBy: string; note: string };
    typeormWideProjection: Record<'code' | 'defaultSelect' | 'inline' | 'selectedInline' | 'note', string>;
    typeormTransaction: { before: string; code: string; review: string };
    numericSort: { code: string; note: string };
    promiseCombinator: { code: string; all: string; allSettled: string };
    rebuildLookup: { set: string; map: string; note: string };
  };
}
const data = readRuleData<PerformanceData>('examples/performance.json');
const { examples, polyglot, ormBatchReads, prismaWrites, mongooseIndexExamples, templates } = data;

/** Puts values into the {{name}} placeholders of a template. */
function fill(template: string, values: Record<string, string>): string {
  return template.replaceAll(/\{\{(\w+)\}\}/g, (placeholder, name: string) => values[name] ?? placeholder);
}

function fileSystemExample(message: string): ExampleEntry | undefined {
  const method = message.match(/\bfs\.([a-zA-Z]+)Sync\b/)?.[1];
  if (!method) return;
  const { fileSystem } = templates;
  if (method === 'readFile') return examples['node-sync-fs-in-async'];
  if (method === 'exists' || method === 'glob' || method === 'mkdtempDisposable') return fileSystem[method];
  if (Object.hasOwn(fileSystem.commonArguments, method)) {
    const assignment = fileSystem.resultMethods.includes(method) ? 'const result = ' : '';
    const [code, note] = fileSystem.common;
    return [fill(code, { method, assignment, arguments: fileSystem.commonArguments[method] }), note];
  }
  // Descriptor-based fs methods have callback equivalents even where fs/promises requires a
  // FileHandle.
  const [code, note] = fileSystem.fallback;
  return [fill(code, { method }), note];
}

function ormExample(ruleId: string, message: string): ExampleEntry {
  if (ruleId === 'orm-query-in-loop') {
    const owner = Object.keys(ormBatchReads).find((name) => message.startsWith(name)) ?? 'TypeORM';
    return [ormBatchReads[owner], fill(templates.ormQueryInLoop.note, { owner })];
  }
  const { ormCount } = templates;
  if (message.includes('Repository.countBy')) return ormCount.countBy;
  if (message.includes('Repository.count')) return ormCount.count;
  if (message.includes('Model.countDocuments')) return ormCount.countDocuments;
  if (message.includes('Model.count()')) return ormCount.modelCount;
  return ormCount.default;
}

function poolExample(message: string, language: string): FixExample | undefined {
  const { note, clients } = templates.pool;
  const client = Object.keys(clients).find((name) => message.includes(name));
  if (client) return { language, code: clients[client], note };
}

function specializedExample(ruleId: string, message: string, language: string): FixExample | undefined {
  switch (ruleId) {
    case 'typeorm-existence-materialization': {
      const { exists, existsBy, note } = templates.typeormExistence;
      return { language, code: message.includes('Repository.existsBy()') ? existsBy : exists, note };
    }
    case 'typeorm-wide-projection': {
      const projection = templates.typeormWideProjection;
      const select = /Consider (select: \{ [\w$, :]+ \}) to avoid/.exec(message)?.[1];
      return {
        language,
        code: fill(projection.code, { select: select ?? projection.defaultSelect }),
        inline: select ? fill(projection.selectedInline, { select }) : projection.inline,
        note: projection.note,
      };
    }
    case 'typeorm-transaction-in-loop':
      return { language, ...templates.typeormTransaction };
    case 'node-sync-fs-in-async':
    case 'prisma-query-in-loop': {
      const operation = message.match(/\bPrisma (create|update|delete|upsert)\(\)/)?.[1];
      const specialized: ExampleEntry | undefined =
        ruleId === 'node-sync-fs-in-async'
          ? fileSystemExample(message)
          : operation === undefined
            ? undefined
            : prismaWrites[operation];
      if (specialized) return { language, code: specialized[0], note: specialized[1] };
      return;
    }
    case 'numeric-sort-for-extreme': {
      const operator = message.includes('maximum') ? '>' : '<';
      return { language, code: fill(templates.numericSort.code, { operator }), note: templates.numericSort.note };
    }
    case 'promise-combinator-serial-await': {
      const method = message.includes('allSettled') ? 'allSettled' : 'all';
      const combinator = templates.promiseCombinator;
      return { language, code: fill(combinator.code, { method }), note: combinator[method] };
    }
    case 'rebuild-lookup-in-loop': {
      const { map, set, note } = templates.rebuildLookup;
      return { language, code: message.includes('this Map') ? map : set, note };
    }
    case 'pool-created-per-request-or-item':
      return poolExample(message, language);
  }
}

// A Mongoose finding's message names a `schema.index(...)` fix; the SQL example would point at the
// wrong database.
function exampleFor(ruleId: string, languageId: string, message = ''): FixExample | undefined {
  if (ruleId === 'prisma-query-in-loop' && message.startsWith('This map can start many Prisma creates concurrently.'))
    return;
  if (Object.hasOwn(mongooseIndexExamples, ruleId) && message.includes('.index({'))
    return { ...mongooseIndexExamples[ruleId] };
  if (Object.hasOwn(standaloneExamples, ruleId)) return { ...standaloneExamples[ruleId] };
  if (Object.hasOwn(polyglot, ruleId)) {
    const [language, code, note] = polyglot[ruleId];
    return languageId === language ? { language, code, note } : undefined;
  }
  if (!['javascript', 'javascriptreact', 'typescript', 'typescriptreact'].includes(languageId)) return;
  const language = languageId.startsWith('typescript') ? 'typescript' : 'javascript';
  const specialized = specializedExample(ruleId, message, language);
  if (specialized) return specialized;
  const example =
    ruleId === 'orm-query-in-loop' || ruleId === 'orm-count-materialization'
      ? ormExample(ruleId, message)
      : Object.hasOwn(examples, ruleId) && examples[ruleId];
  if (example) {
    const [code, note, snippetLanguage = language] = example;
    if (ruleId === 'orm-query-in-loop')
      return {
        language: snippetLanguage,
        code,
        note,
        inline: templates.ormQueryInLoop.inline,
      };
    return { language: snippetLanguage, code, note };
  }
}

export { exampleFor };
