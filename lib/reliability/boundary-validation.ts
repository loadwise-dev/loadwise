import { isConstDeclaration } from '../shared/analysis/ast-helpers.js';
import { ts } from '../shared/analysis/compiler.js';
import { isValidatingCall } from './json-cast.js';
import type { Block, Expression, Node, SourceFile, Statement, VariableDeclaration } from 'typescript';

function normalized(text: string): string {
  return text.replaceAll(/\s+/g, '').replaceAll('?.', '.');
}

const throwingMethods = new Set(['parse', 'assert', 'assertEquals', 'validateSync']);

function throwingInput(value: Expression): Expression | undefined {
  const call = ts.skipOuterExpressions(value);
  if (!ts.isCallExpression(call) || call.questionDotToken) return;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.questionDotToken) return;
  if (throwingMethods.has(callee.name.text) && isValidatingCall(call)) return call.arguments[0];
}

// An error-returning validator succeeds only after the caller rejects its error.
function rememberValidationError(declaration: VariableDeclaration, errors: Map<string, Expression>): void {
  const { name, initializer } = declaration;
  if (!initializer || !isConstDeclaration(declaration) || !ts.isObjectBindingPattern(name)) return;
  const call = ts.skipOuterExpressions(initializer);
  if (!ts.isCallExpression(call) || !call.arguments[0] || call.questionDotToken) return;
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || callee.questionDotToken || callee.name.text !== 'validate') return;
  for (const element of name.elements) {
    const property = element.propertyName ?? element.name;
    if (ts.isIdentifier(property) && property.text === 'error' && ts.isIdentifier(element.name))
      errors.set(element.name.text, call.arguments[0]);
  }
}

// Index direct statements once. An unconditional check applies to later reads in this block
// and its branches, but never to siblings, the enclosing block, or a nested function.
function createValidatedRootLookup(sourceFile: SourceFile, exitsEarly: (statement: Statement) => boolean) {
  const byBlock = new Map<Node, Map<string, number>>();
  function validations(block: Block | SourceFile): Map<string, number> {
    const cached = byBlock.get(block);
    if (cached) return cached;
    const errors = new Map<string, Expression>();
    const checked = new Map<string, number>();
    const record = (input: Expression | undefined, end: number) => {
      if (!input) return;
      const key = normalized(input.getText(sourceFile));
      if (!checked.has(key)) checked.set(key, end);
    };
    const recordDeclaration = (declaration: VariableDeclaration) => {
      if (declaration.initializer) record(throwingInput(declaration.initializer), declaration.end);
      rememberValidationError(declaration, errors);
    };
    for (const statement of block.statements) {
      if (ts.isExpressionStatement(statement)) record(throwingInput(statement.expression), statement.end);
      if (ts.isVariableStatement(statement)) statement.declarationList.declarations.forEach(recordDeclaration);
      if (ts.isIfStatement(statement) && ts.isIdentifier(statement.expression) && exitsEarly(statement.thenStatement))
        record(errors.get(statement.expression.text), statement.end);
    }
    byBlock.set(block, checked);
    return checked;
  }
  return (root: Expression, read: Node) => {
    const key = normalized(root.getText(sourceFile));
    for (let parent = read.parent; parent && !ts.isFunctionLike(parent); parent = parent.parent) {
      if (!ts.isBlock(parent) && !ts.isSourceFile(parent)) continue;
      const checkedAt = validations(parent).get(key);
      if (checkedAt !== undefined && checkedAt <= read.pos) return true;
    }
    return false;
  };
}

export { createValidatedRootLookup, normalized };
