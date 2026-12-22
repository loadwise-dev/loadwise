// Credentials written into source: known token shapes, signing keys and named secret values.
import path from 'node:path';
import { ts } from '../../shared/analysis/compiler.js';
import { symbolOf } from '../../shared/analysis/ast-semantics.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { hasProviderCredential, textLinesAround } from '../../shared/provider-credentials.js';
import { isSampleCredentialPath, repositoryRelativePath } from '../sample-credential-path.js';
import type { RepositoryRootCache } from '../sample-credential-path.js';
import { completePrivateKeyEvidence, providerTokenEvidence } from '../../shared/review-first-rules.js';
import { hasCompletePrivateKey, isPlaceholderBindingName } from '../private-key-body.js';
import { shannonEntropy } from '../credential-entropy.js';
import { impactRank } from '../../shared/reporting/impact-levels.js';
import { impactByRule } from '../../shared/rules/security/rule-ids.js';
import { reportsWeakJwtSecret } from '../phase5-rules.js';
import {
  fileMentions,
  libraryInfo,
  libraryFunction,
  resolveConstant,
  propertyKeyName,
  lastSegment,
  nameWords,
} from './shared.js';
import type {
  CallExpression,
  Expression,
  Node,
  StringLiteralLike,
  TemplateHead,
  TemplateLiteralLikeNode,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const message =
  'A credential is hardcoded here and will be readable by anyone with the repository or the build. Load it from the environment or a secret manager and rotate the exposed value.';
const lowEntropyReason = 'The value has low entropy; confirm it is a real credential and not a label or sample.';
const fixtureReason = 'Credential-shaped literal in a test or fixture source.';

// Token formats come from the shared provider table; only the key block is a source-specific shape.
const privateKeyBlock = /-----BEGIN (?:RSA |EC |OPENSSH |DSA |ENCRYPTED )?PRIVATE KEY-----\s*[A-Za-z0-9+/=\s]{40,}/;
// Quick gate so that ordinary strings skip the key block regex.
const privateKeyMarker = /PRIVATE KEY/;
const shortestKnownCredential = 20;
const shortestNamedSecret = 12;
const shortestSigningKey = 6;
const highEntropyBits = 3.2;
const highEntropyClasses = 3;
const namedSecretSuffixes = [
  'secret',
  'password',
  'passwd',
  'apikey',
  'jwtsecret',
  'privatekey',
  'accesstoken',
  'authtoken',
  'clientsecret',
  'encryptionkey',
];
const strongPlaceholderFragments = [
  'changeme',
  'change-me',
  'change_me',
  'your',
  'xxx',
  'example',
  'dummy',
  'placeholder',
  'replace',
  'todo',
  'sample',
  'insert',
  'redacted',
  'fake',
  '${',
  '***',
  '...',
];
const placeholderWords = new Set([
  'secret',
  'password',
  'passwd',
  'test',
  'dev',
  'default',
  'demo',
  'foo',
  'bar',
  'local',
  'localhost',
  'none',
  'null',
  'undefined',
  'token',
  'key',
  'admin',
  'abc',
  'my',
  'super',
  'jwt',
  'api',
  'access',
  'auth',
  'the',
  'for',
  'this',
  'is',
  'here',
  'string',
  'value',
  'random',
  'some',
]);
const sampleNameWords = new Set(['example', 'examples', 'sample', 'demo', 'mock', 'fake', 'dummy', 'fixture', 'seed']);
const sampleFileName = /example|swagger|openapi|mock|fixture|seed|demo|sample|stub/i;
// Publishable keys are meant to ship in client code: PostHog project keys and Stripe publishable
// keys.
const publicKeyShape = /^(?:phc_|pk_(?:live|test)_)/;
const signingKeyCalls: Record<string, Set<string>> = {
  jsonwebtoken: new Set(['sign', 'verify']),
  crypto: new Set(['createHmac']),
};

function isEnvironmentVariableName(value: string) {
  return /^[A-Z][A-Z0-9_]*$/.test(value);
}

// Letters in any script, so translated labels such as 'API-Schlüssel' count too.
function isIdentifierLike(value: string) {
  return /^\p{L}+(?:[-_. :/]\p{L}+)*$/u.test(value);
}

// Words ending in "here", such as `session_cookie_secret_key_here`: an instruction to fill in a value.
function isFillInPhrase(value: string) {
  const words = nameWords(value);
  return isIdentifierLike(value) && words.length > 1 && words.at(-1) === 'here';
}

function isUrlOrPath(value: string) {
  return /^(?:[a-z][a-z0-9+.-]*:\/\/|\.{0,2}\/)/i.test(value);
}

function hasStrongPlaceholder(value: string) {
  if (/^<[^<>]+>$/.test(value)) return true;
  const lowered = value.toLowerCase();
  return strongPlaceholderFragments.some((fragment) => {
    if (!/^[a-z]/.test(fragment)) return lowered.includes(fragment);
    return (
      lowered.startsWith(fragment) ||
      lowered.endsWith(fragment) ||
      lowered.includes('-' + fragment + '-') ||
      lowered.includes('_' + fragment + '_')
    );
  });
}

// Self-describing test text such as 'ci-test-app-secrets-key-32-chars-min': an explicit label
// prefix followed by at least three lowercase words, which random credentials do not form.
const selfLabelledPlaceholder = /^(?:ci-test|test|dummy|fake|mock)-(?:[a-z]{2,}-){2,}[a-z0-9]+(?:-[a-z0-9]+)*$/;

function isPlaceholder(value: string, name: string) {
  if (hasStrongPlaceholder(value)) return true;
  const normalized = value.toLowerCase().replaceAll(/[^a-z0-9]/g, '');
  if (name && normalized === name.toLowerCase().replaceAll(/[^a-z0-9]/g, '')) return true;
  return nameWords(value).every((word) => placeholderWords.has(word) || /^\d+$/.test(word));
}

function characterClasses(value: string) {
  return [/[a-z]/, /[A-Z]/, /[0-9]/, /[^A-Za-z0-9]/].filter((pattern) => pattern.test(value)).length;
}

function hasSecretName(name: string) {
  const normalized = name.toLowerCase().replaceAll(/[^a-z0-9]/g, '');
  return namedSecretSuffixes.some((suffix) => normalized.endsWith(suffix));
}

function isRepeatedCharacters(value: string) {
  return new Set(value).size <= 2;
}

// The context of one token is centred on the token's own line, so a multi-line literal is judged line by line. The
// token's characters need no escapes, so its first occurrence in the literal's source text gives that line.
function sourceLinesAround(
  literal: StringLiteralLike | TemplateLiteralLikeNode,
  context: SecurityRuleContext,
  token: string,
) {
  const { sourceFile } = context;
  const start = literal.getStart(sourceFile);
  const offset = sourceFile.text.slice(start, literal.getEnd()).indexOf(token);
  const { line } = sourceFile.getLineAndCharacterOfPosition(start + Math.max(0, offset));
  return textLinesAround(sourceFile.text, sourceFile.getLineStarts(), line);
}

function checkKnownCredential(literal: StringLiteralLike | TemplateLiteralLikeNode, context: SecurityRuleContext) {
  const text = literal.text ?? ('rawText' in literal ? literal.rawText : undefined);
  if (!text || text.length < shortestKnownCredential) return;
  const hasPrivateKey =
    privateKeyMarker.test(text) &&
    privateKeyBlock.test(text) &&
    !publicKeyShape.test(text) &&
    !hasStrongPlaceholder(text);
  const nearby = (token: string) => sourceLinesAround(literal, context, token);
  if (!hasPrivateKey && !hasProviderCredential(text, nearby)) return;
  const isFixture =
    !context.fileContext.isTestSource && classifyExecutionContext(context.sourceFile).runtime === 'test-fixture';
  if (isFixture) return context.report(literal, 'hardcoded-secret', message, fixtureReason);
  context.report(
    literal,
    'hardcoded-secret',
    message,
    undefined,
    knownCredentialConfidence(literal, text, hasPrivateKey, context, () => hasProviderCredential(text, nearby, true)),
  );
}

// Repository roots found during one program's analysis, so a scan neither repeats the lookup nor sees an older scan's.
const repositoryRootsByProgram = new WeakMap<object, RepositoryRootCache>();

// The file's path from its repository root; outside a repository, from the analysed project's tsconfig folder, so a
// project scanned from elsewhere keeps its own `examples/` folder in the path.
function credentialPath({ program, sourceFile }: SecurityRuleContext): string {
  let cache = repositoryRootsByProgram.get(program);
  if (!cache) repositoryRootsByProgram.set(program, (cache = new Map()));
  const configFile = program.getCompilerOptions().configFilePath;
  const projectRoot = typeof configFile === 'string' ? path.dirname(configFile) : process.cwd();
  return repositoryRelativePath(sourceFile.fileName, projectRoot, cache);
}

// A provider token that is secret material (not an identifier such as a Twilio key SID) is confirmed by its format,
// and a key block only when its body is a whole key and its binding
// does not call it a placeholder (forms and docs show truncated blocks under names like `keyPlaceholder`). Neither is
// confirmed in an example, demo, sample, test or fixture path.
function knownCredentialConfidence(
  literal: Node,
  text: string,
  hasPrivateKey: boolean,
  context: SecurityRuleContext,
  hasProviderSecret: () => boolean,
) {
  if (isSampleCredentialPath(credentialPath(context))) return;
  if (!hasPrivateKey) {
    if (!hasProviderSecret()) return;
    return { confidence: 'confirmed' as const, confidenceReason: providerTokenEvidence };
  }
  if (!hasCompletePrivateKey(text) || targetNames(literal).some(isPlaceholderBindingName)) return;
  return { confidence: 'confirmed' as const, confidenceReason: completePrivateKeyEvidence };
}

function environmentName(expression: Expression) {
  const node = ts.skipOuterExpressions(expression);
  const key = ts.isPropertyAccessExpression(node)
    ? node.name.text
    : ts.isElementAccessExpression(node) && ts.isStringLiteralLike(node.argumentExpression)
      ? node.argumentExpression.text
      : undefined;
  const object =
    ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node) ? node.expression : undefined;
  return object && object.getText() === 'process.env' ? key : undefined;
}

// The names a literal is stored under: through `process.env.X || 'literal'` fallbacks, then its
// declaration.
function targetNames(literal: Node): string[] {
  const names: (string | undefined)[] = [];
  let current = literal;
  for (;;) {
    const parent = current.parent;
    if (ts.isParenthesizedExpression(parent) || ts.isAsExpression(parent) || ts.isSatisfiesExpression(parent)) {
      current = parent;
    } else if (
      ts.isBinaryExpression(parent) &&
      parent.right === current &&
      (parent.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
        parent.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken)
    ) {
      names.push(environmentName(parent.left));
      current = parent;
    } else break;
  }
  const parent = current.parent;
  if (ts.isVariableDeclaration(parent) && parent.initializer === current && ts.isIdentifier(parent.name))
    names.push(parent.name.text);
  else if (ts.isPropertyAssignment(parent) || ts.isPropertyDeclaration(parent))
    names.push(propertyKeyName(parent.name));
  else if (ts.isParameter(parent) && parent.initializer === current && ts.isIdentifier(parent.name))
    names.push(parent.name.text);
  else if (
    ts.isBinaryExpression(parent) &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    parent.right === current
  )
    names.push(lastSegment(parent.left));
  return names.filter((name): name is string => Boolean(name));
}

const runtimeConfigFile = /(?:^|[\\/])config(?:[\\/]|$)/i;

function isProcessEnvAccess(node: Node): boolean {
  return (
    (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
    ts.isPropertyAccessExpression(node.expression) &&
    ts.isIdentifier(node.expression.expression) &&
    node.expression.expression.text === 'process' &&
    node.expression.name.text === 'env'
  );
}

// The left operand must itself yield the env value; `'Bearer ' + process.env.X` is always truthy.
function suppliesEnvValue(node: Node): boolean {
  if (ts.isParenthesizedExpression(node) || ts.isNonNullExpression(node)) return suppliesEnvValue(node.expression);
  // `x || 'configured'` is always truthy, so a fallback after it never runs.
  if (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind === ts.SyntaxKind.BarBarToken &&
    ts.isStringLiteralLike(node.right) &&
    node.right.text !== ''
  )
    return false;
  if (
    ts.isBinaryExpression(node) &&
    (node.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
      node.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken)
  )
    return suppliesEnvValue(node.left) || suppliesEnvValue(node.right);
  if (ts.isCallExpression(node)) return suppliesEnvValue(node.expression);
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node))
    return isProcessEnvAccess(node) || suppliesEnvValue(node.expression);
  return false;
}

function isEnvFallback(node: Node): boolean {
  for (let current: Node | undefined = node.parent; current; current = current.parent) {
    if (
      ts.isBinaryExpression(current) &&
      (current.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
        current.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken)
    ) {
      return node.pos >= current.right.pos && node.end <= current.right.end && suppliesEnvValue(current.left);
    }
    if (ts.isStatement(current) || ts.isFunctionLike(current)) break;
  }
  return false;
}

function isEnvValidationSnippet(literal: StringLiteralLike, context: SecurityRuleContext): boolean {
  if (literal.text !== 'Env.schema.secret()') return false;
  const field = literal.parent;
  if (!ts.isPropertyAssignment(field) || !ts.isObjectLiteralExpression(field.parent)) return false;
  const selection = field.parent.parent;
  if (!ts.isElementAccessExpression(selection) || selection.expression !== field.parent) return false;
  const variable = selection.parent;
  if (!ts.isVariableDeclaration(variable) || !ts.isIdentifier(variable.name)) return false;
  const declarations = variable.parent;
  if (!ts.isVariableDeclarationList(declarations) || !(declarations.flags & ts.NodeFlags.Const)) return false;
  const declaration = declarations.parent;
  if (!ts.isVariableStatement(declaration) || !ts.isBlock(declaration.parent)) return false;
  const statements = declaration.parent.statements;
  const next = statements[statements.indexOf(declaration) + 1];
  if (!next || !ts.isExpressionStatement(next) || !ts.isAwaitExpression(next.expression)) return false;
  const call = next.expression.expression;
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const { expression: receiver, name } = call.expression;
  if (name.text !== 'defineEnvValidations' || !ts.isIdentifier(receiver)) return false;
  const binding = context.checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!binding || !ts.isVariableDeclaration(binding) || !(binding.parent.flags & ts.NodeFlags.Const)) return false;
  const factory = binding.initializer && ts.isAwaitExpression(binding.initializer) && binding.initializer.expression;
  if (!factory || !ts.isCallExpression(factory) || !ts.isPropertyAccessExpression(factory.expression)) return false;
  if (
    factory.expression.expression.kind !== ts.SyntaxKind.ThisKeyword ||
    factory.expression.name.text !== 'createCodemods'
  )
    return false;
  const [options] = call.arguments;
  if (!options || !ts.isObjectLiteralExpression(options) || options.properties.length !== 1) return false;
  const [variables] = options.properties;
  if (!ts.isPropertyAssignment(variables) || propertyKeyName(variables.name) !== 'variables') return false;
  if (!ts.isObjectLiteralExpression(variables.initializer) || variables.initializer.properties.length !== 1)
    return false;
  const [configured] = variables.initializer.properties;
  const validation = context.checker.getSymbolAtLocation(variable.name);
  if (
    !validation ||
    !ts.isPropertyAssignment(configured) ||
    !ts.isIdentifier(configured.initializer) ||
    context.checker.getSymbolAtLocation(configured.initializer) !== validation
  )
    return false;
  const selectedValue = configured.initializer;
  const declarationName = variable.name;
  function usedElsewhere(node: Node): boolean {
    if (
      ts.isIdentifier(node) &&
      node !== declarationName &&
      node !== selectedValue &&
      node.text === selectedValue.text &&
      symbolOf(node, context.checker) === validation
    )
      return true;
    return ts.forEachChild(node, usedElsewhere) ?? false;
  }
  return !usedElsewhere(declaration.parent);
}

function checkNamedSecret(literal: StringLiteralLike, context: SecurityRuleContext) {
  const value = literal.text;
  if (value.length < shortestNamedSecret || /\s/.test(value)) return;
  const name = targetNames(literal).find(hasSecretName);
  if (!name) return;
  if (isEnvironmentVariableName(value) || isUrlOrPath(value)) return;
  if (hasStrongPlaceholder(value) || selfLabelledPlaceholder.test(value)) return;
  const deployableFallback = runtimeConfigFile.test(context.sourceFile.fileName) || isEnvFallback(literal);
  // `'session_secret_key_here'` was never filled in, so every deployment shares this known value.
  if (deployableFallback && isFillInPhrase(value)) return context.report(literal, 'hardcoded-secret', message);
  if (isIdentifierLike(value) || publicKeyShape.test(value)) return;
  if (!deployableFallback && isPlaceholder(value, name)) return;
  if (characterClasses(value) < 2) return;
  if (isRepeatedCharacters(value)) return;
  if (isEnvValidationSnippet(literal, context))
    return context.report(
      literal,
      'hardcoded-secret',
      'This string is passed to an environment schema generator.',
      'Matches an environment-schema code generation pattern.',
    );
  const strong = characterClasses(value) >= highEntropyClasses && shannonEntropy(value) >= highEntropyBits;
  if (strong) return context.report(literal, 'hardcoded-secret', message);
  context.report(literal, 'hardcoded-secret', message, lowEntropyReason);
}

// `postgres://app:<password>@db.internal/app`: the password in a URL's user information. In a
// template head such as `postgres://app:<password>@${host}`, the host is interpolated after the `@`.
const urlPassword = /^[a-z][a-z0-9+.-]*:\/\/[^\s:/?#@]*:([^\s/?#@]+)@[^\s/?#@]/i;
const templateHeadUrlPassword = /^[a-z][a-z0-9+.-]*:\/\/[^\s:/?#@]*:([^\s/?#@]+)@$/i;
const shortestUrlPassword = 8;
// `{{ db_password }}`, `$(DB_PASSWORD)`, `%DB_PASSWORD%` and `__DB_PASSWORD__` are filled in by a template or deploy step.
const templatePlaceholder = /^(?:\{\{.*\}\}|\$\(.*\)|%[^%]+%|__.+__)$/s;

function decodedUrlPart(part: string) {
  try {
    return decodeURIComponent(part);
  } catch {
    // Malformed escapes: judge the text as written.
    return part;
  }
}

// Only passwords that look generated are reported; `postgres:postgres@localhost` style defaults
// and placeholders stay quiet.
function checkUrlPassword(
  literal: StringLiteralLike | TemplateHead,
  context: SecurityRuleContext,
  pattern = urlPassword,
) {
  const written = pattern.exec(literal.text)?.[1];
  if (!written) return;
  const password = decodedUrlPart(written);
  if (password.length < shortestUrlPassword || isEnvironmentVariableName(password)) return;
  if (templatePlaceholder.test(password)) return;
  if (isPlaceholder(password, '') || selfLabelledPlaceholder.test(password) || isRepeatedCharacters(password)) return;
  if (characterClasses(password) < highEntropyClasses || shannonEntropy(password) < highEntropyBits) return;
  context.report(literal, 'hardcoded-secret', message);
}

function isSampleName(name: string | undefined) {
  return name !== undefined && nameWords(name).some((word) => sampleNameWords.has(word));
}

const samplePersonaValues = /^(?:john\s+doe|jane\s+doe|john@doe\.com|jane@doe\.com)$/i;
// Every string inside an object asks about it, so the scan runs once per object, not once per
// string. The answer depends only on the object's own syntax, so a reused node keeps it.
const sampleObjectLiterals = new WeakMap<Node, boolean>();

function isSampleObjectLiteral(node: Node): boolean {
  if (!ts.isObjectLiteralExpression(node)) return false;
  const cached = sampleObjectLiterals.get(node);
  if (cached !== undefined) return cached;
  const isSample = node.properties.some(
    (prop) =>
      ts.isPropertyAssignment(prop) &&
      ts.isStringLiteralLike(prop.initializer) &&
      samplePersonaValues.test(prop.initializer.text.trim()),
  );
  sampleObjectLiterals.set(node, isSample);
  return isSample;
}

// API documentation samples (`@ApiBody({ example: { password: 'Pass123!' } })`,
// `REGISTRATION_EXAMPLE = {...}`, or template previews with placeholder personas like 'John Doe')
// are not credentials.
function isDocumentationSample(literal: Node, context: SecurityRuleContext) {
  if (sampleFileName.test(context.sourceFile.fileName.split(/[\\/]/).pop() ?? '')) return true;
  return Boolean(
    ts.findAncestor(literal, (node: Node) => {
      if (isSampleObjectLiteral(node)) return true;
      if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name)) return isSampleName(node.name.text);
      if (ts.isPropertyAssignment(node) || ts.isPropertyDeclaration(node))
        return isSampleName(propertyKeyName(node.name));
      return false;
    }),
  );
}

function checkStringLiteral(literal: StringLiteralLike, context: SecurityRuleContext) {
  if (literal.text === undefined) return;
  checkKnownCredential(literal, context);
  if (context.fileContext.isTestSource || context.sourceFile.isDeclarationFile) return;
  if (isDocumentationSample(literal, context)) return;
  checkNamedSecret(literal, context);
  checkUrlPassword(literal, context);
}

function checkTemplateText(template: TemplateLiteralLikeNode, context: SecurityRuleContext) {
  checkKnownCredential(template, context);
  if (!ts.isTemplateHead(template) || context.fileContext.isTestSource || context.sourceFile.isDeclarationFile) return;
  if (!isDocumentationSample(template, context)) checkUrlPassword(template, context, templateHeadUrlPassword);
}

// The literal behind a signing-key argument, through `process.env.X || 'literal'` and a same-file
// const.
function keyLiteral(expression: Expression, checker: CheckerAdapter): StringLiteralLike | undefined {
  const node = ts.skipOuterExpressions(expression);
  if (
    ts.isBinaryExpression(node) &&
    (node.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
      node.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken)
  )
    return keyLiteral(node.right, checker);
  const resolved = resolveConstant(node, checker);
  if (ts.isStringLiteralLike(resolved)) return resolved;
}

// `createHmac('sha256', 'label').update(id).digest('hex').slice(0, 8)` derives a short
// deterministic resource-name suffix rather than a cryptographic authentication tag.
function isTruncatedHmacSuffix(call: CallExpression): boolean {
  let current: Node = call;
  for (;;) {
    const access = current.parent;
    const nextCall = access?.parent;
    if (
      !ts.isPropertyAccessExpression(access) ||
      access.expression !== current ||
      !nextCall ||
      !ts.isCallExpression(nextCall)
    )
      break;
    if (nextCall.expression !== access) break;
    if (
      (access.name.text === 'slice' || access.name.text === 'substring') &&
      nextCall.arguments.length === 2 &&
      ts.isNumericLiteral(nextCall.arguments[0]) &&
      ts.isNumericLiteral(nextCall.arguments[1]) &&
      Number(nextCall.arguments[0].text) === 0 &&
      Number(nextCall.arguments[1].text) <= 16
    ) {
      return true;
    }
    current = nextCall;
  }
  return false;
}

function reportSigningKey(keyExpression: Expression, context: SecurityRuleContext, contextualReason?: string) {
  const literal = keyLiteral(keyExpression, context.checker);
  if (!literal || literal.text.length < shortestSigningKey || hasStrongPlaceholder(literal.text)) return;
  if (isEnvironmentVariableName(literal.text) || publicKeyShape.test(literal.text)) return;
  context.report(literal, 'hardcoded-secret', message, contextualReason);
}

const jwtWeakSecretRule = 'jwt-weak-secret-literal';

// Suppress the generic finding only when the more specific JWT rule will survive reporting filters.
function jwtRuleEnabled(context: SecurityRuleContext): boolean {
  const policy = context.policy;
  return (
    policy?.isRuleEnabled?.(jwtWeakSecretRule, context.sourceFile.fileName) !== false &&
    policy?.ignoredRules?.includes(jwtWeakSecretRule) !== true &&
    impactRank(impactByRule[jwtWeakSecretRule]) >= impactRank(policy?.minImpact)
  );
}

function checkSigningKey(call: CallExpression, context: SecurityRuleContext) {
  if (context.fileContext.isTestSource || context.sourceFile.isDeclarationFile) return;
  if (!fileMentions(context.sourceFile, ['jsonwebtoken', 'crypto', 'express-session'])) return;
  const info = libraryInfo(call, context);
  if (!info?.module) return;
  if (info.module === 'express-session') {
    const options = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
    if (!options || !ts.isObjectLiteralExpression(options)) return;
    const property = options.properties.findLast(
      (member) =>
        (ts.isPropertyAssignment(member) || ts.isShorthandPropertyAssignment(member)) &&
        propertyKeyName(member.name) === 'secret',
    );
    if (!property || (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property))) return;
    const value = resolveConstant(
      ts.isPropertyAssignment(property) ? property.initializer : property.name,
      context.checker,
    );
    if (ts.isArrayLiteralExpression(value)) {
      for (const element of value.elements) reportSigningKey(element, context);
    } else reportSigningKey(value, context);
    return;
  }
  const name = libraryFunction(call, context, Object.keys(signingKeyCalls));
  if (info.module === 'jsonwebtoken' && jwtRuleEnabled(context) && reportsWeakJwtSecret(call, context)) return;
  if (name && signingKeyCalls[info.module]?.has(name) && call.arguments[1]) {
    const reason =
      name === 'createHmac' && isTruncatedHmacSuffix(call)
        ? 'The HMAC output is truncated to a short suffix, suggesting a deterministic label rather than a secret MAC.'
        : undefined;
    reportSigningKey(call.arguments[1], context, reason);
  }
}

export { checkStringLiteral, checkTemplateText, checkSigningKey };
