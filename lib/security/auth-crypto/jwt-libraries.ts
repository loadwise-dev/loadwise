// Call shapes of the JWT libraries beyond jsonwebtoken: jose builders, fast-jwt factories and
// passport-jwt strategies. Each shape needs import evidence; an unknown receiver matches nothing.
import { ts } from '../../performance/engine/compiler.js';
import { importedFrom } from '../bindings.js';
import { fileMentions, libraryFunction } from './shared.js';
import type { CallExpression, Expression, NewExpression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const jose = 'jose';
const fastJwt = 'fast-jwt';
const passportJwt = 'passport-jwt';
const nestPassport = '@nestjs/passport';

// `Name` imported from `module`, or `ns.Name` on a namespace, default or require binding of it.
function isExportOf(expression: Expression, module: string, name: string, checker: CheckerAdapter) {
  const target = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(target)) {
    const binding = importedFrom(target, checker);
    return binding?.module === module && binding.exported === name;
  }
  if (!ts.isPropertyAccessExpression(target) || target.name.text !== name) return false;
  const namespace = importedFrom(ts.skipOuterExpressions(target.expression), checker);
  return namespace?.module === module && (namespace.exported === '*' || namespace.exported === 'default');
}

interface BuilderChain {
  construction: NewExpression;
  links: string[];
}

// `new SignJWT(p).setA().setB()`: the constructor at the root of one unbroken method chain and the
// methods called on the way. A builder held in a variable can be changed by other statements, so it
// is not a chain.
function builderChain(receiver: Expression): BuilderChain | undefined {
  const links: string[] = [];
  let node = ts.skipOuterExpressions(receiver);
  while (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
    links.push(node.expression.name.text);
    node = ts.skipOuterExpressions(node.expression.expression);
  }
  return ts.isNewExpression(node) ? { construction: node, links } : undefined;
}

// `new <joseClass>(...)....<terminal>(...)` as one chain.
function joseBuilderCall(call: CallExpression, joseClass: string, terminal: string, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, [jose])) return;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== terminal) return;
  const chain = builderChain(callee.expression);
  if (chain && isExportOf(chain.construction.expression, jose, joseClass, context.checker)) return chain;
}

// `UnsecuredJWT.decode(token)` from jose.
function isUnsecuredJwtDecode(call: CallExpression, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, [jose])) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'decode' &&
    isExportOf(callee.expression, jose, 'UnsecuredJWT', context.checker)
  );
}

// The fast-jwt `factory(...)` call that made the function `callee` calls: `createDecoder()(token)`
// or `const decode = createDecoder(); decode(token)`.
function fastJwtFactoryCall(
  callee: Expression,
  factory: string,
  context: SecurityRuleContext,
): CallExpression | undefined {
  if (!fileMentions(context.sourceFile, [fastJwt])) return;
  let target = ts.skipOuterExpressions(callee);
  if (ts.isIdentifier(target)) {
    const declaration = context.checker.getSymbolAtLocation(target)?.valueDeclaration;
    if (
      !declaration ||
      !ts.isVariableDeclaration(declaration) ||
      !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ||
      !declaration.initializer
    )
      return;
    target = ts.skipOuterExpressions(declaration.initializer);
  }
  if (ts.isCallExpression(target) && isFastJwtFactory(target, factory, context)) return target;
}

function isFastJwtFactory(call: CallExpression, factory: string, context: SecurityRuleContext) {
  return fileMentions(context.sourceFile, [fastJwt]) && libraryFunction(call, context, [fastJwt]) === factory;
}

function isPassportJwtStrategy(expression: Expression, checker: CheckerAdapter) {
  return isExportOf(expression, passportJwt, 'Strategy', checker);
}

// `extends Strategy` from passport-jwt, or Nest's `extends PassportStrategy(Strategy)`.
function extendsPassportJwtStrategy(heritage: Expression, checker: CheckerAdapter) {
  const base = ts.skipOuterExpressions(heritage);
  if (isPassportJwtStrategy(base, checker)) return true;
  return (
    ts.isCallExpression(base) &&
    base.arguments.length > 0 &&
    isExportOf(base.expression, nestPassport, 'PassportStrategy', checker) &&
    isPassportJwtStrategy(base.arguments[0], checker)
  );
}

// The options argument of a passport-jwt strategy: `new Strategy(options, verify)` or the
// `super(options)` of a class that extends it.
function passportJwtOptions(node: CallExpression | NewExpression, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, [passportJwt])) return;
  if (ts.isNewExpression(node)) {
    return isPassportJwtStrategy(node.expression, context.checker) ? node.arguments?.[0] : undefined;
  }
  if (node.expression.kind !== ts.SyntaxKind.SuperKeyword) return;
  const owner = ts.findAncestor(node, ts.isClassLike);
  const extendsClause = owner?.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword);
  const [base] = extendsClause?.types ?? [];
  return base && extendsPassportJwtStrategy(base.expression, context.checker) ? node.arguments[0] : undefined;
}

export {
  fastJwt,
  jose,
  fastJwtFactoryCall,
  isFastJwtFactory,
  isUnsecuredJwtDecode,
  joseBuilderCall,
  passportJwtOptions,
};
