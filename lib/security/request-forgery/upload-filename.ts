// upload-client-filename: multer disk storage that saves each upload under the file name the client
// sent.
import { ts } from '../../performance/engine/compiler.js';
import { strip, nameText, calleeName } from './shared.js';
import { aliasInitializer, basenameArgument, nameBeforeSuffix } from './upload-name-values.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionExpression,
  MethodDeclaration,
  Node,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'upload-client-filename';
const message =
  'Uploads are saved under the file name the client sent, so an upload with the same name replaces an earlier file and the client picks the extension it is served with. Generate the stored name (for example `randomUUID()` plus an allowlisted extension) and keep the original name as data.';

// String methods that keep the name recognisable: `file.originalname.replace(/\s/g, '_')` still
// collides.
const preservingMethods = new Set(['replace', 'replaceAll', 'toLowerCase', 'trim', 'normalize', 'toString']);
const maxDepth = 4;

function filenameCallback(
  options: Expression | undefined,
): MethodDeclaration | ArrowFunction | FunctionExpression | undefined {
  const literal = strip(options);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  for (const property of literal.properties) {
    if (nameText(property.name) !== 'filename') continue;
    if (ts.isMethodDeclaration(property)) return property;
    const value = ts.isPropertyAssignment(property) ? strip(property.initializer) : undefined;
    if (value && (ts.isArrowFunction(value) || ts.isFunctionExpression(value))) return value;
  }
}

// True when `expression` is the client's name itself, possibly re-cased, with characters replaced,
// reduced to its base name or followed by a constant suffix.
function isClientName(
  expression: Expression | undefined,
  fileName: string,
  context: SecurityRuleContext,
  depth = 0,
): boolean {
  const node = strip(expression);
  if (!node || depth > maxDepth) return false;
  const next = (child: Expression | undefined) => isClientName(child, fileName, context, depth + 1);
  if (ts.isPropertyAccessExpression(node)) {
    const object = strip(node.expression);
    return node.name.text === 'originalname' && ts.isIdentifier(object) && object.text === fileName;
  }
  if (ts.isIdentifier(node)) return next(aliasInitializer(node, context.checker));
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
  const callback = filenameCallback(call.arguments[0]);
  if (!callback) return;
  const [, file, done] = callback.parameters;
  if (!file || !done || !ts.isIdentifier(file.name) || !ts.isIdentifier(done.name) || !callback.body) return;
  const fileName = file.name.text;
  const doneName = done.name.text;
  (function visit(node: Node): void {
    if (ts.isCallExpression(node) && calleeName(node) === doneName && ts.isIdentifier(strip(node.expression))) {
      const stored = node.arguments[1];
      if (stored && isClientName(stored, fileName, context)) context.report(node, ruleId, message);
    }
    ts.forEachChild(node, visit);
  })(callback.body);
}

export { checkDiskStorage, ruleId, message, preservingMethods };
