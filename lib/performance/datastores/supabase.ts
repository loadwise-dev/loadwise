import { ts } from '../../shared/analysis/compiler.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { constInitializer, effectiveProperty, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { mayWriteLimit } from '../request/http-options-writes.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const packages = ['@supabase/supabase-js'];
const supabaseReadSteps = new Set([
  'select',
  'eq',
  'neq',
  'gt',
  'gte',
  'lt',
  'lte',
  'like',
  'ilike',
  'is',
  'in',
  'contains',
  'containedBy',
  'overlaps',
  'rangeGt',
  'rangeGte',
  'rangeLt',
  'rangeLte',
  'rangeAdjacent',
  'not',
  'textSearch',
  'throwOnError',
  'abortSignal',
  'returns',
  'overrideTypes',
  'filter',
  'match',
  'or',
  'order',
  'range',
  'limit',
  'single',
  'maybeSingle',
]);

const headKeys = ['head'];

function selectsHeadOnly(options: Expression | undefined, checker: CheckerAdapter): boolean {
  const argument = unwrapExpression(options);
  if (!argument) return false;
  const alias = ts.isIdentifier(argument) ? argument : undefined;
  const value = alias ? constInitializer(alias, checker) : argument;
  if (!value || !ts.isObjectLiteralExpression(value)) return false;
  const head = effectiveProperty(value, 'head', { guardSpreadGetters: true });
  return (
    head !== undefined &&
    head !== 'unknown' &&
    ts.isPropertyAssignment(head) &&
    unwrapExpression(head.initializer)?.kind === ts.SyntaxKind.TrueKeyword &&
    (!alias ||
      (value.getSourceFile() === alias.getSourceFile() && !mayWriteLimit(value, alias, headKeys, headKeys, checker)))
  );
}

function supabaseRead(call: CallExpression, context: PerformanceRuleContext) {
  let current = call;
  const steps = new Set<string>();
  const inValues: Expression[] = [];
  let previous: string | undefined;
  let headOnly = false;
  while (ts.isPropertyAccessExpression(current.expression)) {
    const access = current.expression;
    const method = access.name.text;
    if (method === 'from') {
      if (
        previous === 'select' &&
        declaredInPackage(access, context.checker, packages) &&
        context.isPackageType(access.expression, packages, ['SupabaseClient'])
      )
        return { steps, headOnly, inValues };
      return;
    }
    const receiver = ts.skipOuterExpressions(access.expression);
    if (!supabaseReadSteps.has(method) || !ts.isCallExpression(receiver)) return;
    steps.add(method);
    if (method === 'select') headOnly = selectsHeadOnly(current.arguments[1], context.checker);
    if (method === 'in' && current.arguments[1]) inValues.push(current.arguments[1]);
    previous = method;
    current = receiver;
  }
}

export { supabaseReadSteps, supabaseRead };
