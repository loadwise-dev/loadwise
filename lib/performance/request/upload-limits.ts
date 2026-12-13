import { ts } from '../../shared/analysis/compiler.js';
import {
  effectiveProperty,
  resolveImportedBinding,
  staticFalsy,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Identifier, Node, ObjectLiteralExpression, SourceFile } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import { checkMultipartReader } from './multipart-readers.js';

interface UploadHelper {
  index: number;
  packages: readonly string[];
}

// Position of the options argument for each upload helper.
const NEST_INTERCEPTORS = new Map([
  ['FileInterceptor', 1],
  ['FilesInterceptor', 2],
  ['FileFieldsInterceptor', 1],
  ['AnyFilesInterceptor', 0],
]);
const NEST_PACKAGES = ['@nestjs/platform-express'];
const MULTER_PACKAGES = ['multer', '@types/multer'];
const BUSBOY_PACKAGES = ['busboy', '@types/busboy'];
const FILEUPLOAD_PACKAGES = ['express-fileupload', '@types/express-fileupload'];
// Packages whose default export is the upload helper itself.
const DEFAULT_EXPORT_HELPERS = new Map([
  ['multer', MULTER_PACKAGES],
  ['busboy', BUSBOY_PACKAGES],
  ['express-fileupload', FILEUPLOAD_PACKAGES],
]);
const UPLOAD_MODULES = [...DEFAULT_EXPORT_HELPERS.keys(), ...NEST_PACKAGES];
const uploadFiles = new WeakMap<SourceFile, boolean>();

// Resolving a binding asks the checker, and most files never load an upload package, so only files
// whose text quotes one (in an import or a require) are searched.
function quotesUploadModule(file: SourceFile): boolean {
  let quotes = uploadFiles.get(file);
  if (quotes === undefined) {
    quotes = UPLOAD_MODULES.some((name) => ["'", '"', '`'].some((quote) => file.text.includes(quote + name + quote)));
    uploadFiles.set(file, quotes);
  }
  return quotes;
}

// The export an identifier is bound to, so `import { FileInterceptor as Upload }` and
// `const upload = require('multer')` count.
function boundName(callee: Identifier, checker: CheckerAdapter): string | undefined {
  if (!quotesUploadModule(callee.getSourceFile())) return;
  const binding = resolveImportedBinding(callee, checker);
  if (binding?.exported !== 'default' && binding?.exported !== '*') return binding?.exported;
  return DEFAULT_EXPORT_HELPERS.has(binding.module) ? binding.module : undefined;
}

function uploadHelper(name: string | undefined): UploadHelper | undefined {
  const packages = name === undefined ? undefined : DEFAULT_EXPORT_HELPERS.get(name);
  if (packages) return { index: 0, packages };
  const index = name === undefined ? undefined : NEST_INTERCEPTORS.get(name);
  return index === undefined ? undefined : { index, packages: NEST_PACKAGES };
}

// A binding that names no helper, such as a project re-export, falls back to the local name for the
// type check to confirm.
function calleeHelper(callee: Expression, checker: CheckerAdapter): UploadHelper | undefined {
  if (ts.isIdentifier(callee)) return uploadHelper(boundName(callee, checker)) ?? uploadHelper(callee.text);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  const name = staticMemberName(callee);
  // Preserve the existing typed .multer member behavior. Nest option positions require a namespace.
  if (ts.isPropertyAccessExpression(callee) && name === 'multer') return uploadHelper(name);
  const owner = unwrapExpression(callee.expression);
  if (!ts.isIdentifier(owner) || !quotesUploadModule(callee.getSourceFile())) return;
  const binding = resolveImportedBinding(owner, checker);
  if (binding?.exported === '*' && NEST_PACKAGES.includes(binding.module)) return uploadHelper(name);
}

// busboy applies fileSize only when it is a number, so `0` is a limit that truncates every file,
// while the other statically falsy values (`0n` included) leave uploads unlimited.
function isUnsetValue(value: Expression, checker: CheckerAdapter): boolean {
  if (!staticFalsy(value, checker)) return false;
  const expression = unwrapExpression(value);
  if (ts.isNumericLiteral(expression)) return false;
  return !(
    ts.isPrefixUnaryExpression(expression) &&
    (expression.operator === ts.SyntaxKind.PlusToken || expression.operator === ts.SyntaxKind.MinusToken) &&
    ts.isNumericLiteral(unwrapExpression(expression.operand))
  );
}

function usesReceiver(node: Node): boolean {
  const { kind } = node;
  if (kind === ts.SyntaxKind.ThisKeyword || kind === ts.SyntaxKind.SuperKeyword) return true;
  return ts.forEachChild(node, usesReceiver) === true;
}

// A getter can run while its object is spread and change which values subsequently get copied. One
// on the object itself can add or replace an option before it is read, through `this` or `super`.
function hasMutatingGetter(object: ObjectLiteralExpression): boolean {
  const pending = [object];
  for (let current = pending.pop(); current; current = pending.pop()) {
    for (const property of current.properties) {
      if (ts.isGetAccessorDeclaration(property) && (current !== object || usesReceiver(property))) return true;
      if (!ts.isSpreadAssignment(property)) continue;
      const spread = unwrapExpression(property.expression);
      if (ts.isObjectLiteralExpression(spread)) pending.push(spread);
    }
  }
  return false;
}

function hasUnknownPrototype(object: ObjectLiteralExpression): boolean {
  return object.properties.some(
    (property) =>
      ts.isPropertyAssignment(property) &&
      !ts.isComputedPropertyName(property.name) &&
      staticPropertyName(property.name) === '__proto__' &&
      unwrapExpression(property.initializer).kind !== ts.SyntaxKind.NullKeyword,
  );
}

// Multer reads these keys normally, so a missing own property may still have an inherited value.
function uploadProperty(object: ObjectLiteralExpression, key: 'limits' | 'fileSize') {
  if (hasMutatingGetter(object)) return 'unknown';
  const property = effectiveProperty(object, key);
  return property === undefined && hasUnknownPrototype(object) ? 'unknown' : property;
}

// 'limited' when fileSize is set or cannot be judged statically, otherwise 'missing'. The last write
// of each key decides; busboy reads any falsy `limits` as none.
function limitStatus(options: Expression | undefined, checker: CheckerAdapter): 'limited' | 'missing' {
  if (!options) return 'missing';
  const literal = unwrapExpression(options);
  if (!ts.isObjectLiteralExpression(literal)) return 'limited';
  const limits = uploadProperty(literal, 'limits');
  if (!limits) return 'missing';
  if (limits === 'unknown' || !ts.isPropertyAssignment(limits)) return 'limited';
  if (staticFalsy(limits.initializer, checker)) return 'missing';
  const limitsLiteral = unwrapExpression(limits.initializer);
  if (!ts.isObjectLiteralExpression(limitsLiteral)) return 'limited';
  const fileSize = uploadProperty(limitsLiteral, 'fileSize');
  if (!fileSize) return 'missing';
  if (fileSize === 'unknown' || !ts.isPropertyAssignment(fileSize)) return 'limited';
  return isUnsetValue(fileSize.initializer, checker) ? 'missing' : 'limited';
}

// MulterModule.register({ limits }) in another file also caps uploads; that is not visible from
// here.
function check(node: CallExpression, context: PerformanceRuleContext): void {
  checkMultipartReader(node, context);
  const callee = unwrapExpression(node.expression);
  const helper = calleeHelper(callee, context.checker);
  if (!helper || !context.isPackageType(callee, helper.packages)) return;
  if (node.arguments.slice(0, helper.index + 1).some(ts.isSpreadElement)) return;
  if (limitStatus(node.arguments[helper.index], context.checker) !== 'missing') return;
  const name = ts.isIdentifier(callee) ? callee.text : staticMemberName(callee);
  const maxBytes = context.ruleOption?.('upload-without-size-limit', 'maxBytes');
  const message =
    helper.packages === BUSBOY_PACKAGES
      ? `\`${name}\` has no \`limits.fileSize\`, and busboy accepts files of any size by default. A large upload can fill memory or disk wherever the file stream goes. Choose a byte limit that supports the files this endpoint accepts.`
      : helper.packages === FILEUPLOAD_PACKAGES
        ? `\`${name}\` has no \`limits.fileSize\`, and express-fileupload accepts files of any size by default, holding each one in memory unless \`useTempFiles\` is set. Choose a byte limit that supports the files this endpoint accepts.`
        : `\`${name}\` has no local \`limits.fileSize\`. Large files can exhaust memory with memory storage. Check the application's effective upload limits, including any global Multer configuration, and choose a byte limit that supports the files this endpoint accepts.`;
  context.report(callee, 'upload-without-size-limit', message, undefined, {
    uploadOptionsIndex: helper.index,
    ...(typeof maxBytes === 'number' ? { uploadMaxBytes: maxBytes } : {}),
  });
}

export { check };
