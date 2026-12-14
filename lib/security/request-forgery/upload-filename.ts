// upload-client-filename: multer disk storage that saves each upload under the file name the client
// sent.
import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty, singleUseConstValue } from '../../shared/analysis/ast-semantics.js';
import { strip, nameText } from './shared.js';
import { aliasInitializer, basenameArgument, nameBeforeSuffix, namedCallback } from './upload-name-values.js';
import type { CallExpression, Expression, Node, ParameterDeclaration } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'upload-client-filename';
const message =
  'Uploads are saved under the file name the client sent, so an upload with the same name replaces an earlier file and the client picks the extension it is served with. Generate the stored name (for example `randomUUID()` plus an allowlisted extension) and keep the original name as data.';

// String methods that keep the name recognisable: `file.originalname.replace(/\s/g, '_')` still
// collides.
const preservingMethods = new Set(['replace', 'replaceAll', 'toLowerCase', 'trim', 'normalize', 'toString']);
const maxDepth = 4;

function filenameCallback(options: Expression, context: SecurityRuleContext) {
  const literal = singleUseConstValue(options, context.checker);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  const property = effectiveProperty(literal, 'filename', { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  return namedCallback(ts.isPropertyAssignment(property) ? property.initializer : property, context.checker);
}

// True when `expression` is the client's name itself, possibly re-cased, with characters replaced,
// reduced to its base name or followed by a constant suffix.
function isClientName(
  expression: Expression | undefined,
  file: ParameterDeclaration,
  context: SecurityRuleContext,
  depth = 0,
): boolean {
  const node = strip(expression);
  if (!node || depth > maxDepth) return false;
  const next = (child: Expression | undefined) => isClientName(child, file, context, depth + 1);
  if (ts.isPropertyAccessExpression(node)) {
    const object = strip(node.expression);
    return (
      node.name.text === 'originalname' &&
      ts.isIdentifier(object) &&
      context.checker.getSymbolAtLocation(object)?.valueDeclaration === file
    );
  }
  if (ts.isIdentifier(node)) {
    const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
    if (declaration && ts.isBindingElement(declaration) && declaration.parent === file.name)
      return (
        ts.isObjectBindingPattern(file.name) &&
        !declaration.dotDotDotToken &&
        nameText(declaration.propertyName ?? declaration.name) === 'originalname'
      );
    return next(aliasInitializer(node, context.checker));
  }
  if (ts.isCallExpression(node)) {
    const name = basenameArgument(node, context);
    if (name) return next(name);
    const callee = node.expression;
    return ts.isPropertyAccessExpression(callee) && preservingMethods.has(callee.name.text) && next(callee.expression);
  }
  const named = nameBeforeSuffix(node);
  return named !== undefined && next(named);
}

function checkDiskStorage(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length) return;
  const callee = strip(call.expression);
  if (ts.isPropertyAccessExpression(callee) && callee.name.text !== 'diskStorage') return;
  const library = context.libraryCall(call);
  if (library?.module !== 'multer' || (library.method ?? library.exported) !== 'diskStorage') return;
  const callback = filenameCallback(call.arguments[0], context);
  if (!callback || callback.getSourceFile() !== call.getSourceFile()) return;
  const [, file, done] = callback.parameters;
  if (!file || !done || !ts.isIdentifier(done.name) || !callback.body) return;
  (function visit(node: Node): void {
    if (
      ts.isCallExpression(node) &&
      context.checker.getSymbolAtLocation(strip(node.expression))?.valueDeclaration === done
    ) {
      const stored = node.arguments[1];
      if (stored && isClientName(stored, file, context)) context.report(node, ruleId, message);
    }
    ts.forEachChild(node, visit);
  })(callback.body);
}

export { checkDiskStorage, ruleId, message, preservingMethods };
