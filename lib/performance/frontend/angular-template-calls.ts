// angular-template-method-call: a template binding that calls a component method (or reads a
// getter) whose body loops over a collection. Angular re-evaluates every binding on each change
// detection pass, so the loop reruns even when nothing it reads has changed.
import { ts } from '../../shared/analysis/compiler.js';
import { propertyName } from '../schema/ts-helpers.js';
import {
  HTML_COMMENT,
  QUOTED_TEXT,
  metadataProperty,
  stringValueOf,
  type ExternalTemplate,
} from './frontend-render-perf.js';
import { angularLocalNames, interpolationExpressions } from './template-tracking.js';
import { isArrayValue, walkSkippingFunctions } from './frontend-helpers.js';
import type {
  Block,
  ClassDeclaration,
  GetAccessorDeclaration,
  MethodDeclaration,
  Node,
  ObjectLiteralExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

type Member = MethodDeclaration | GetAccessorDeclaration;

// Array methods that visit every element (or sort them) each time they run.
const ITERATING_ARRAY_METHODS = new Set([
  'every',
  'filter',
  'find',
  'findIndex',
  'findLast',
  'findLastIndex',
  'flatMap',
  'forEach',
  'map',
  'reduce',
  'reduceRight',
  'some',
  'sort',
  'toSorted',
]);
// Interpolations, then property, `bind-` and structural attribute values. Event bindings `(click)` run only on
// their event, so they are never read.
const BOUND_ATTRIBUTE = /\s(?:\[[^\]\s(=]+\]|bind-[\w.-]+|\*[\w-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')/g;
const CONTROL_FLOW_BLOCK = /@(?:else\s+if|if|switch|case|for|defer)\s*\(/g;
const LET_DECLARATION = /@let\s+[$\w]+\s*=([^;]*);/g;
// The pipe name after a single `|` (`amount | currency`) names a pipe, never a component member; `||` is not a pipe.
const PIPE_NAME = /((?<!\|)\|(?!\|))\s*[$A-Z_a-z][$\w]*/g;

function isLoopStatement(node: Node): boolean {
  return (
    ts.isForStatement(node) ||
    ts.isForOfStatement(node) ||
    ts.isForInStatement(node) ||
    ts.isWhileStatement(node) ||
    ts.isDoStatement(node)
  );
}

// `this.other()` or `this.other`: a member the body uses, so a cheap wrapper around a loop counts too.
function thisMemberName(node: Node): string | undefined {
  if (!ts.isPropertyAccessExpression(node) || node.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
  return node.name.text;
}

// A getter runs when read; a method runs only when called, so `return this.calculate;` hands back the function.
function runsMember(node: Node, member: Member): boolean {
  if (ts.isGetAccessorDeclaration(member)) return true;
  return ts.isCallExpression(node.parent) && node.parent.expression === node;
}

// Nested functions are skipped: a callback the member only defines or returns does not run when the binding is read,
// while one passed to an iterating array method is already counted at its call.
function iteratesDirectly(body: Block, checker: CheckerAdapter): boolean {
  let iterates = false;
  walkSkippingFunctions(body, (node) => {
    if (iterates) return;
    if (isLoopStatement(node)) iterates = true;
    else if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const callee = node.expression;
      iterates = ITERATING_ARRAY_METHODS.has(callee.name.text) && isArrayValue(callee.expression, checker);
    }
  });
  return iterates;
}

// Instance methods and getters with a body that loop, directly or through another such member.
function loopingMembers(classNode: ClassDeclaration, checker: CheckerAdapter): Map<string, Member> {
  const members = new Map<string, { member: Member; body: Block }>();
  for (const member of classNode.members) {
    const isCandidate = ts.isMethodDeclaration(member) || ts.isGetAccessorDeclaration(member);
    if (!isCandidate || !member.body || !ts.isIdentifier(member.name)) continue;
    if (member.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword)) continue;
    members.set(member.name.text, { member, body: member.body });
  }
  const looping = new Map<string, Member>();
  for (const [name, { member, body }] of members) if (iteratesDirectly(body, checker)) looping.set(name, member);
  let grew = true;
  while (grew) {
    grew = false;
    for (const [name, { member, body }] of members) {
      if (looping.has(name)) continue;
      let usesLooping = false;
      walkSkippingFunctions(body, (node) => {
        const used = thisMemberName(node);
        const usedMember = used === undefined ? undefined : looping.get(used);
        if (usedMember && runsMember(node, usedMember)) usesLooping = true;
      });
      if (usesLooping) {
        looping.set(name, member);
        grew = true;
      }
    }
  }
  return looping;
}

// The text after an opening parenthesis up to its matching close.
function parenthesized(text: string, start: number): string {
  let depth = 1;
  let quote = '';
  for (let index = start; index < text.length; index++) {
    if (quote) {
      if (text[index] === '\\') index++;
      else if (text[index] === quote) quote = '';
      continue;
    }
    if (text[index] === "'" || text[index] === '"' || text[index] === '`') {
      quote = text[index];
      continue;
    }
    if (text[index] === '(') depth++;
    else if (text[index] === ')' && --depth === 0) return text.slice(start, index);
  }
  return text.slice(start);
}

function boundExpressions(template: string): string[] {
  const text = template.replaceAll(HTML_COMMENT, '');
  const expressions = [
    ...interpolationExpressions(text),
    ...Array.from(text.matchAll(BOUND_ATTRIBUTE), (match) => match[1] ?? match[2]),
    ...Array.from(text.matchAll(CONTROL_FLOW_BLOCK), (match) => parenthesized(text, match.index + match[0].length)),
    ...Array.from(text.matchAll(LET_DECLARATION), (match) => match[1]),
  ];
  return expressions.map((expression) =>
    expression.replaceAll(QUOTED_TEXT, "''").replaceAll(PIPE_NAME, (_match, operator: string) => operator),
  );
}

// `total()` or `this.total()` for a method; any read of `total` for a getter.
function referencePattern(name: string, member: Member): RegExp {
  const escaped = name.replaceAll('$', String.raw`\$`);
  const call = ts.isMethodDeclaration(member) ? String.raw`\s*\(` : '';
  return new RegExp(String.raw`(?:(?<![.\w$])|(?<=(?<![.\w$])this\s*\.\s*))${escaped}(?![\w$])${call}`, 'g');
}

const OBJECT_KEY_BEFORE = /[{,]\s*$/;
const OBJECT_KEY_AFTER = /^\s*:/;

// An object-literal key such as `total` in `[ngClass]="{ total: big }"` names a class, not the getter.
function readsMember(expression: string, pattern: RegExp): boolean {
  for (const match of expression.matchAll(pattern)) {
    const isObjectKey =
      OBJECT_KEY_BEFORE.test(expression.slice(0, match.index)) &&
      OBJECT_KEY_AFTER.test(expression.slice(match.index + match[0].length));
    if (!isObjectKey) return true;
  }
  return false;
}

// Only an explicit `ChangeDetectionStrategy.OnPush`; `.Default` keeps checking on every pass.
function isOnPush(metadata: ObjectLiteralExpression): boolean {
  return metadata.properties.some(
    (property) =>
      propertyName(property) === 'changeDetection' &&
      ts.isPropertyAssignment(property) &&
      property.initializer.getText().trimEnd().endsWith('.OnPush'),
  );
}

function templateTexts(metadata: ObjectLiteralExpression, external: ExternalTemplate | undefined): string[] {
  const texts: string[] = [];
  const inline = metadataProperty(metadata, 'template');
  const inlineText = inline && stringValueOf(inline.initializer);
  if (inlineText) texts.push(inlineText);
  if (external) texts.push(external.text);
  return texts;
}

function checkTemplateMethodCalls(
  classNode: ClassDeclaration,
  metadata: ObjectLiteralExpression,
  template: ExternalTemplate | undefined,
  context: PerformanceRuleContext,
): void {
  const texts = templateTexts(metadata, template);
  if (!texts.length) return;
  const looping = loopingMembers(classNode, context.checker);
  if (!looping.size) return;
  const locals = new Set(texts.flatMap((text) => [...angularLocalNames(text)]));
  const expressions = texts.flatMap(boundExpressions);
  const onPush = isOnPush(metadata);
  for (const [name, member] of looping) {
    if (locals.has(name)) continue;
    const pattern = referencePattern(name, member);
    if (!expressions.some((expression) => readsMember(expression, pattern))) continue;
    const reference = ts.isMethodDeclaration(member) ? `${name}()` : name;
    context.report(
      member.name,
      'angular-template-method-call',
      `The template binds \`${reference}\`, which loops over a collection, so Angular reruns that loop on every change detection pass of this component even when nothing it reads has changed. Compute the value once when its inputs change: a \`computed()\` signal, a field updated where the data changes, or a pure pipe.`,
      onPush
        ? 'With a non-default change detection strategy the binding reruns only when this component is checked; dismiss if the collection stays small.'
        : undefined,
    );
  }
}

export { checkTemplateMethodCalls };
