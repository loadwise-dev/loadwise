// The scope evidence MongoDB-style collection calls need, shared by the Mongoose and MongoDB driver
// policies: the filter argument, the update or replacement document, inserted documents and
// aggregation pipelines.
import { ts } from '../../performance/engine/compiler.js';
import { scopeEvidence } from '../../performance/analysis/scope-evidence.js';
import { mongoSyntax, objectEntries, scopedDocument, scopedFilter, scopedMongoUpdate } from './object-filter.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter, ScopePolicy } from '../../shared/types.js';

const { plain } = scopeEvidence();

const filterCalls = new Set(['find', 'findOne', 'countDocuments', 'deleteOne', 'deleteMany', 'findOneAndDelete']);
const updateCalls = new Set(['updateOne', 'updateMany', 'findOneAndUpdate']);
const replaceCalls = new Set(['replaceOne', 'findOneAndReplace']);
const insertCalls = new Set(['insertOne', 'insertMany']);
// Stages that read another collection, which carries its own scope.
const foreignStages = new Set(['$lookup', '$graphLookup', '$unionWith']);
const mongoOperations = new Set([
  ...filterCalls,
  ...updateCalls,
  ...replaceCalls,
  ...insertCalls,
  'distinct',
  'aggregate',
  'estimatedDocumentCount',
]);

interface MongoEvidence {
  detail: string;
  contextualReason?: string;
}

function constrain(scope: ScopePolicy): MongoEvidence {
  return {
    detail:
      'Constrain the filter on ' + scope.field + ' to the scalar returned by the configured authorization function.',
  };
}

// The first stage must be a scoped `$match`; a later lookup reads another collection.
function pipelineEvidence(pipeline: Expression | undefined, scope: ScopePolicy, checker: CheckerAdapter) {
  const stages = pipeline && plain(pipeline);
  if (!stages || !ts.isArrayLiteralExpression(stages)) return constrain(scope);
  const first = objectEntries(stages.elements[0], checker);
  if (!first || first.size !== 1 || !scopedFilter(first.get('$match'), scope, checker, mongoSyntax(scope.field)))
    return {
      detail: 'Start the pipeline with a $match on ' + scope.field + ' from the configured authorization function.',
    };
  const foreign = stages.elements.some((stage) => {
    const entries = objectEntries(stage, checker);
    return !entries || [...entries.keys()].some((key) => foreignStages.has(key));
  });
  if (foreign)
    return {
      detail: 'The pipeline reads other collections. Verify their scope separately.',
      contextualReason: 'Lookups and opaque stages need a separate scope review.',
    };
}

// What a collection call lacks to prove the scope; `bareFieldsAreSet` is Mongoose's update casting.
function mongoEvidence(
  operation: string,
  args: readonly (Expression | undefined)[],
  scope: ScopePolicy,
  checker: CheckerAdapter,
  bareFieldsAreSet: boolean,
): MongoEvidence | undefined {
  const syntax = mongoSyntax(scope.field);
  if (operation === 'estimatedDocumentCount')
    return { detail: 'This counts every document. Use countDocuments with the scoped filter.' };
  if (operation === 'aggregate') return pipelineEvidence(args[0], scope, checker);
  if (insertCalls.has(operation) || operation === 'create') {
    const data = args[0] && plain(args[0]);
    const many = data && ts.isArrayLiteralExpression(data);
    if (operation === 'insertMany' && !many)
      return { detail: 'Insert a literal array so each document can be checked.' };
    // Mongoose accepts either an array of documents followed by options, or positional documents.
    const rows = many ? data.elements : operation === 'create' ? args : [data];
    if (!rows.length || !rows.every((row) => scopedDocument(row, scope, checker, true)))
      return {
        detail: 'Each inserted document needs ' + scope.field + ' set by the configured authorization function.',
      };
    return;
  }
  const filter = operation === 'distinct' ? args[1] : args[0];
  if (!scopedFilter(filter, scope, checker, syntax)) return constrain(scope);
  if (updateCalls.has(operation) && !scopedMongoUpdate(args[1], scope, checker, bareFieldsAreSet))
    return { detail: 'Verify the update preserves the authorized scope with explicit update operators.' };
  if (replaceCalls.has(operation) && !scopedDocument(args[1], scope, checker, true))
    return {
      detail: 'The replacement document needs ' + scope.field + ' set by the configured authorization function.',
    };
}

export { mongoEvidence, mongoOperations };
