// unbounded-list-query and orm-deep-offset for postgres.js queries, which are tagged templates
// (sql`select ...`) that the call-based checks never see.
import { ts } from '../../shared/analysis/compiler.js';
import { enclosingRequestHandler, reachesResponse } from '../request/request-handlers.js';
import { checkHandlerOffset } from './offset-pagination.js';
import { message } from './unbounded-list-queries.js';
import { sqlCode } from './sql-statement-text.js';
import { NO_SCHEMA_REASON, isUnboundedSelect } from './unbounded-list-builders.js';
import { RULE_ID as UNBOUNDED_RULE_ID, checkHandlerPageSize } from './unbounded-list-page-size.js';
import type { Expression, Node, TaggedTemplateExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const POSTGRES_PACKAGES = ['postgres'];
const SQL_TYPES = ['Sql', 'TransactionSql', 'ReservedSql'];
const OFFSET_BEFORE_VALUE = /\boffset\s*$/i;
const LIMIT_BEFORE_VALUE = /\blimit\s*$/i;
const LABEL = 'This postgres.js query';

/** The query text with `$n` for each substitution, and the text right before each substitution. */
interface QueryText {
  text: string;
  values: { before: string; value: Expression }[];
}

function queryText(node: TaggedTemplateExpression): QueryText {
  const template = node.template;
  if (ts.isNoSubstitutionTemplateLiteral(template)) return { text: template.text, values: [] };
  let text = template.head.text;
  const values = template.templateSpans.map((span, index) => {
    const before = index === 0 ? template.head.text : template.templateSpans[index - 1].literal.text;
    text += `$${index + 1}${span.literal.text}`;
    return { before, value: span.expression };
  });
  return { text, values };
}

function containsTemplate(node: Node): boolean {
  return (
    ts.isTaggedTemplateExpression(node) || !!ts.forEachChild(node, (child) => containsTemplate(child) || undefined)
  );
}

// A substitution that can add SQL, such as a nested sql`limit 10` fragment, may hold the limit.
// `sql(columns)` only expands identifiers or values.
function mayAddSql(value: Expression, tag: Expression, context: PerformanceRuleContext): boolean {
  if (containsTemplate(value)) return true;
  const helperCall = ts.isCallExpression(value) && value.expression.getText() === tag.getText();
  return !helperCall && context.isPackageType(value, POSTGRES_PACKAGES);
}

// A fragment inside another query is judged with that query.
function isNestedFragment(node: TaggedTemplateExpression): boolean {
  return !!ts.findAncestor(
    node.parent,
    (ancestor) => ts.isTemplateSpan(ancestor) || (ts.isFunctionLike(ancestor) && 'quit'),
  );
}

function check(node: TaggedTemplateExpression, context: PerformanceRuleContext): void {
  if (!context.isPackageType(node.tag, POSTGRES_PACKAGES, SQL_TYPES)) return;
  if (isNestedFragment(node)) return;
  const handler = enclosingRequestHandler(node);
  if (!handler) return;
  const { text, values } = queryText(node);
  const offset = values.find(({ before }) => OFFSET_BEFORE_VALUE.test(sqlCode(before)));
  if (offset) checkHandlerOffset(node.tag, `The offset of ${LABEL.toLowerCase()}`, offset.value, handler, context);
  const limit = values.find(({ before }) => LIMIT_BEFORE_VALUE.test(sqlCode(before)));
  if (limit) checkHandlerPageSize(node.tag, `The page size of ${LABEL.toLowerCase()}`, limit.value, handler, context);
  if (!isUnboundedSelect(text) || values.some(({ value }) => mayAddSql(value, node.tag, context))) return;
  if (!reachesResponse(node, handler)) return;
  context.report(node.tag, UNBOUNDED_RULE_ID, message(LABEL, 'a request handler'), NO_SCHEMA_REASON);
}

export { check };
