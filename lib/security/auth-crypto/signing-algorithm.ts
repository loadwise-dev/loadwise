import { hash } from 'node:crypto';
import { ts } from '../../performance/engine/compiler.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { libraryFunction } from './shared.js';
import type { CallExpression, Expression, Node, SourceFile } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const defaultSigningAlgorithm = 'HS256';

function algorithmInSignOptions(call: CallExpression) {
  const argument = call.arguments[2];
  if (!argument) return defaultSigningAlgorithm;
  const options = ts.skipOuterExpressions(argument);
  if (ts.isArrowFunction(options) || ts.isFunctionExpression(options)) return defaultSigningAlgorithm;
  if (!ts.isObjectLiteralExpression(options) || effectiveProperty(options, 'algorithms') !== undefined) return;
  let algorithm = defaultSigningAlgorithm;
  for (const property of options.properties) {
    if (!ts.isPropertyAssignment(property) || ts.isComputedPropertyName(property.name)) return;
    if (property.name.text === 'header') return;
    if (property.name.text !== 'algorithm') continue;
    const value = ts.skipOuterExpressions(property.initializer);
    if (!ts.isStringLiteralLike(value) || !/^(?:HS|RS|PS|ES)(?:256|384|512)$/.test(value.text)) return;
    algorithm = value.text;
  }
  return algorithm;
}

// Only a locally resolved constant or imported key has a stable binding we can compare across calls.
function keyBinding(argument: Expression, context: SecurityRuleContext): Node | undefined {
  const key = ts.skipOuterExpressions(argument);
  if (!ts.isIdentifier(key)) return;
  const [declaration] = context.checker.getSymbolAtLocation(key)?.declarations ?? [];
  if (!declaration) return;
  if (ts.isImportSpecifier(declaration) || ts.isImportClause(declaration)) return declaration;
  if (ts.isVariableDeclaration(declaration) && hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const))
    return declaration;
}

const sourceHashes = new WeakMap<SourceFile, string>();

export function signingSourceHash(sourceFile: SourceFile) {
  const existing = sourceHashes.get(sourceFile);
  if (existing) return existing;
  const digest = hash('sha256', sourceFile.text);
  sourceHashes.set(sourceFile, digest);
  return digest;
}

const algorithmsByFile = new WeakMap<SourceFile, Map<Node, Set<string | undefined>>>();

export function signingAlgorithm(verify: CallExpression, context: SecurityRuleContext) {
  const key = keyBinding(verify.arguments[1], context);
  if (!key) return;
  let byKey = algorithmsByFile.get(context.sourceFile);
  if (!byKey) {
    const result = new Map<Node, Set<string | undefined>>();
    function visit(node: Node): void {
      if (
        ts.isCallExpression(node) &&
        node.arguments.length >= 2 &&
        libraryFunction(node, context, ['jsonwebtoken']) === 'sign'
      ) {
        const binding = keyBinding(node.arguments[1], context);
        if (binding) {
          const algorithms = result.get(binding) ?? new Set<string | undefined>();
          algorithms.add(algorithmInSignOptions(node));
          result.set(binding, algorithms);
        }
      }
      ts.forEachChild(node, visit);
    }
    visit(context.sourceFile);
    algorithmsByFile.set(context.sourceFile, result);
    byKey = result;
  }
  const algorithms = byKey.get(key);
  return algorithms?.size === 1 ? [...algorithms][0] : undefined;
}
