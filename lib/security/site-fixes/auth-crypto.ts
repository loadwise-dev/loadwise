// Rule id -> build({ finding, node, sourceFile, text, load }) => { edits, note } | undefined; see
// lib/performance/site-fix.cjs.
import { calleeName } from '../../performance/analysis/call-syntax.js';
import {
  ts,
  addProperty,
  ancestor,
  calleeCall,
  replaceNode,
  requireReview,
} from '../../performance/site-fixes/helpers.js';
import { newImportInsertion } from '../../shared/fix/import-text-edits.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import { signingSourceHash } from '../auth-crypto/signing-algorithm.js';
import { mathRandomMessage } from '../auth-crypto/random.js';
import { nameText } from '../exposure/literals.js';
import type { CallExpression, ImportDeclaration, Node, PropertyAssignment, SourceFile } from 'typescript';
import type { FixResult, SiteFixBuilder, SiteFixInput, TextEdit } from '../../shared/types.js';

const suggestedBcryptCost = 12;
const secureRandomImport = "import { randomInt } from 'node:crypto';";
// crypto-js `encrypt`/`decrypt` take the message first, not an algorithm name.
const messageFirstCipherCalls = new Set(['encrypt', 'decrypt']);

function tlsVerificationFix({ finding, node }: SiteFixInput): FixResult | undefined {
  if (!node || finding.contextualReason) return;
  const property = ancestor(node, ts.isPropertyAssignment);
  if (!property || !ts.isObjectLiteralExpression(property.parent) || property.getStart() !== node.getStart()) return;
  const name = nameText(property.name);
  if (name === undefined || !['rejectUnauthorized', 'verifyIdentity', 'strictSSL'].includes(name)) return;
  const options = property.parent.properties;
  if (
    options.some((option) => ts.isSpreadAssignment(option) || (!!option.name && ts.isComputedPropertyName(option.name)))
  )
    return;
  if (options.filter((option) => !!option.name && nameText(option.name) === name).length !== 1) return;
  if (property.initializer.kind !== ts.SyntaxKind.FalseKeyword) return;
  // Review only, never part of `--fix --yes`: with a self-signed or hostname-mismatched certificate
  // this stops working the day TLS is switched on.
  const note =
    'Enables this TLS verification option. Do not apply until the CA certificate (`ca`) is configured for this connection: a self-signed or hostname-mismatched certificate is rejected once verification is on. Verify the server hostname, driver hostname checks and trust chain in your deployment, and update any comment that says verification is skipped.';
  const edits = [replaceNode(property.initializer, 'true')];
  const comment = sameLineComment(property);
  if (!comment) return { edits, requiresReview: true, note };
  return {
    edits: [...edits, comment],
    requiresReview: true,
    note: note + ' Removes the comment beside it, which described the disabled value.',
  };
}

// The comment after `option: false,` on the same line explains the old value and would contradict
// the new one.
function sameLineComment(property: PropertyAssignment): TextEdit | undefined {
  const text = property.getSourceFile().text;
  const comma = /^[ \t]*,/.exec(text.slice(property.end));
  const position = property.end + (comma ? comma[0].length : 0);
  const comments = ts.getTrailingCommentRanges(text, position);
  if (!comments?.length) return;
  return { start: position, end: comments[comments.length - 1].end, text: '' };
}

function bcryptCostFix({ finding, node }: SiteFixInput): FixResult | undefined {
  if (!node || !ts.isNumericLiteral(node)) return;
  if (typeof finding.bcryptMinimumCost === 'number' && finding.bcryptMinimumCost > suggestedBcryptCost) return;
  return {
    edits: [{ start: node.getStart(), end: node.end, text: String(suggestedBcryptCost) }],
    note: `${suggestedBcryptCost} is a common choice; measure the hashing time on your hardware and adjust.`,
  };
}

function jwtVerifyFix({ finding, node, text, sourceFile }: SiteFixInput): FixResult | undefined {
  const call = node && calleeCall(node);
  if (!call || text === undefined || !sourceFile || finding.signingSourceHash !== signingSourceHash(sourceFile)) return;
  if (calleeName(call) !== 'verify' || call.arguments.length < 2) return;
  const algorithm = finding.signingAlgorithm;
  if (typeof algorithm !== 'string' || !/^(?:HS|RS|PS|ES)(?:256|384|512)$/.test(algorithm)) return;
  const property = `algorithms: ['${algorithm}']`;
  const options = call.arguments[2] && ts.skipOuterExpressions(call.arguments[2]);
  const note = `Local sign calls using this key expression suggest ${algorithm}. Verify the issuer policy, rotated keys and algorithms of existing tokens before applying.`;
  if (!options || ts.isArrowFunction(options) || ts.isFunctionExpression(options)) {
    const end = call.arguments[1].end;
    return { edits: [{ start: end, end, text: `, { ${property} }` }], requiresReview: true, note };
  }
  if (!ts.isObjectLiteralExpression(options) || effectiveProperty(options, 'algorithms') !== undefined) return;
  return { edits: [addProperty(options, property, text)], requiresReview: true, note };
}

// The largest range `crypto.randomInt` accepts.
const mathRandomIntegerBound = 2 ** 48 - 1;

// `Math.floor(Math.random() * 100)` -> the `Math.floor` call and its integer bound.
function floorOfScaledRandom(randomCall: CallExpression): { floor: CallExpression; bound: number } | undefined {
  let scaled: Node = randomCall;
  while (scaled.parent && ts.isParenthesizedExpression(scaled.parent)) scaled = scaled.parent;
  const product = scaled.parent;
  if (!product || !ts.isBinaryExpression(product) || product.operatorToken.kind !== ts.SyntaxKind.AsteriskToken) return;
  if (product.left !== scaled || !ts.isNumericLiteral(product.right)) return;
  const bound = Number(product.right.text);
  if (!Number.isInteger(bound) || bound < 1 || bound > mathRandomIntegerBound) return;
  let argument: Node = product;
  while (argument.parent && ts.isParenthesizedExpression(argument.parent)) argument = argument.parent;
  const floor = argument.parent;
  const isFloor =
    floor &&
    ts.isCallExpression(floor) &&
    floor.arguments.length === 1 &&
    floor.arguments[0] === argument &&
    floor.expression.getText() === 'Math.floor';
  return isFloor ? { floor, bound } : undefined;
}

function importedRandomInt(declaration: ImportDeclaration) {
  const module = ts.isStringLiteral(declaration.moduleSpecifier) ? declaration.moduleSpecifier.text : '';
  const clause = declaration.importClause;
  const bindings = clause?.namedBindings;
  if ((module !== 'crypto' && module !== 'node:crypto') || clause?.isTypeOnly || !bindings) return;
  if (!ts.isNamedImports(bindings)) return;
  return bindings.elements.find(
    (element) => !element.isTypeOnly && (element.propertyName ?? element.name).text === 'randomInt',
  )?.name;
}

function randomIntBinding(sourceFile: SourceFile, text: string): { name: string; edits: TextEdit[] } | undefined {
  const imports = sourceFile.statements.filter(ts.isImportDeclaration);
  for (const declaration of imports) {
    const binding = importedRandomInt(declaration);
    if (!binding) continue;
    // Fix builders have no type checker. Decline reuse if any second declaration could shadow the import.
    const name = binding.text;
    function shadows(node: Node): true | undefined {
      if (node !== binding && ts.isIdentifier(node) && node.text === name && ts.isDeclarationName(node)) return true;
      return ts.forEachChild(node, shadows);
    }
    if (shadows(sourceFile)) return;
    return { name, edits: [] };
  }
  if (!imports.length || /\brandomInt\b/.test(text)) return;
  const hasNodeImport = imports.some((decl) => {
    const spec = decl.moduleSpecifier && ts.isStringLiteral(decl.moduleSpecifier) ? decl.moduleSpecifier.text : '';
    return spec.startsWith('node:') || spec === 'crypto';
  });
  if (!hasNodeImport) return;
  return { name: 'randomInt', edits: [newImportInsertion(text, sourceFile, imports, [secureRandomImport])] };
}

function insecureRandomFix({ finding, node, sourceFile, text }: SiteFixInput): FixResult | undefined {
  // nanoid/non-secure and shortid findings share the rule but not the `Math.random()` range.
  if (finding.message !== mathRandomMessage) return;
  const randomCall = node && ancestor(node, ts.isCallExpression);
  const shape = randomCall && floorOfScaledRandom(randomCall);
  if (!shape || !sourceFile || text === undefined) return;
  const binding = randomIntBinding(sourceFile, text);
  if (!binding) return;
  return {
    edits: [
      { start: shape.floor.getStart(), end: shape.floor.end, text: `${binding.name}(${shape.bound})` },
      ...binding.edits,
    ],
    note: '`randomInt` draws from the operating system random generator and returns the same range, 0 up to the bound.',
  };
}

// The detector marks the findings an algorithm rename can fix. A fixed-IV or decipher finding would
// keep its defect or stop existing data from decrypting.
function insecureCipherFix({ finding, node }: SiteFixInput): FixResult | undefined {
  if (!node || finding.upgradesToGcm !== true) return;
  const call = calleeCall(node);
  // The finding must sit on the cipher call itself, not on an option inside a call it is nested in.
  if (!call || call.getStart() !== node.getStart() || !call.arguments.length) return;
  if (messageFirstCipherCalls.has(calleeName(call) ?? '')) return;
  const alg = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isStringLiteralLike(alg)) return;
  return {
    edits: [replaceNode(alg, "'aes-256-gcm'")],
    note: 'Upgrades cipher algorithm to `aes-256-gcm`; ensure a 32-byte key, 12-byte IV, and authTag handling are used.',
  };
}

const builders: Record<string, SiteFixBuilder> = {
  'tls-verification-disabled': tlsVerificationFix,
  'bcrypt-low-cost': bcryptCostFix,
  'insecure-random-for-secret': insecureRandomFix,
  'jwt-verify-without-algorithms': jwtVerifyFix,
  'insecure-cipher': requireReview(
    'Switching to `aes-256-gcm` requires a 32-byte key, 12-byte IV, and `getAuthTag()`/`setAuthTag()`.',
    insecureCipherFix,
  ),
};

export default builders;
