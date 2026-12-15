// weak-password-hash, parameter half: a password hashing function (argon2, PBKDF2, scrypt) whose
// work factors are set below the OWASP Password Storage Cheat Sheet minimums.
import { ts } from '../../shared/analysis/compiler.js';
import { relativeToBase } from '../../shared/project-root.js';
import {
  fileMentions,
  findProperty,
  hasSpread,
  libraryFunction,
  libraryInfo,
  referencesOf,
  resolveConstant,
} from './shared.js';
import { containsPasswordName, literalCost, underTestEnvironmentBranch } from './hashing.js';
import type { CallExpression, Expression, Identifier, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'weak-password-hash';
const argon2Modules = ['argon2', '@node-rs/argon2'];
const argon2HashFunctions = new Set(['hash', 'hashSync', 'hashRaw', 'hashRawSync']);
// The memory and time cost each library uses when the option is left out.
const argon2Defaults: Record<string, { memoryCost: number; timeCost: number }> = {
  argon2: { memoryCost: 65536, timeCost: 3 },
  '@node-rs/argon2': { memoryCost: 19456, timeCost: 2 },
};
// OWASP's equivalent argon2id settings: the memory (KiB) needed at time cost 1, 2, 3, 4 and 5 or more.
const owaspArgon2MemoryByTimeCost = [47104, 19456, 12288, 9216, 7168];
const baselineArgon2TimeCost = 2;
const defaultMinimumArgon2MemoryCost = 19456;
// OWASP's PBKDF2 iteration minimums per digest.
const owaspPbkdf2Iterations: Record<string, number> = { sha1: 1_300_000, sha256: 600_000, sha512: 210_000 };
const baselinePbkdf2Digest = 'sha256';
const defaultMinimumPbkdf2Iterations = 600_000;
// OWASP's floor is 2^17; from 2^15 on, block size 8 needs `maxmem` raised past Node's 32 MiB default.
const defaultMinimumScryptCost = 2 ** 15;
const pbkdf2IterationsIndex = 2;
const pbkdf2DigestIndex = 4;
const scryptOptionsIndex = 3;
const evaluationDepthLimit = 8;

interface HashMinimums {
  argon2MemoryCost: number;
  pbkdf2Iterations: number;
  scryptCost: number;
}

const minimumsByContext = new WeakMap<SecurityRuleContext, HashMinimums>();

function configuredMinimums(context: SecurityRuleContext): HashMinimums {
  let minimums = minimumsByContext.get(context);
  if (minimums) return minimums;
  const directory = context.policy?.projectDirectory;
  const options = context.policy?.ruleOptions?.(
    ruleId,
    directory && relativeToBase(directory, context.sourceFile.fileName),
  );
  const option = (name: string, fallback: number) => {
    const value = options?.[name];
    return typeof value === 'number' ? value : fallback;
  };
  minimums = {
    argon2MemoryCost: option('minArgon2MemoryCost', defaultMinimumArgon2MemoryCost),
    pbkdf2Iterations: option('minPbkdf2Iterations', defaultMinimumPbkdf2Iterations),
    scryptCost: option('minScryptCost', defaultMinimumScryptCost),
  };
  minimumsByContext.set(context, minimums);
  return minimums;
}

// A number the code spells out: a literal, a const, `2 ** 16`, `64 * 1024` or `1 << 16`.
function numericValue(expression: Expression, checker: CheckerAdapter, depth = 0): number | undefined {
  const node = resolveConstant(expression, checker);
  if (!ts.isBinaryExpression(node) || depth > evaluationDepthLimit) return literalCost(node, checker);
  const left = numericValue(node.left, checker, depth + 1);
  const right = numericValue(node.right, checker, depth + 1);
  if (left === undefined || right === undefined) return;
  switch (node.operatorToken.kind) {
    case ts.SyntaxKind.AsteriskAsteriskToken:
      return left ** right;
    case ts.SyntaxKind.AsteriskToken:
      return left * right;
    case ts.SyntaxKind.LessThanLessThanToken:
      return left << right;
  }
}

// The options object literal a call receives, unless a spread could override what it spells out.
function optionsObject(argument: Expression | undefined, context: SecurityRuleContext) {
  const node = argument && resolveConstant(argument, context.checker);
  if (!node || !ts.isObjectLiteralExpression(node) || hasSpread(node)) return;
  const passed = ts.skipOuterExpressions(argument);
  return ts.isIdentifier(passed) && isMutated(passed, context) ? undefined : node;
}

// `options.memoryCost = 65536`, `delete options.cost` or `Object.assign(options, ...)` after
// `const options = { ... }` changes what the call receives, so the initializer no longer tells.
function isMutated(identifier: Identifier, context: SecurityRuleContext) {
  return referencesOf(identifier, context.sourceFile, context.checker).some((reference) => {
    const parent = reference.parent;
    if (ts.isCallExpression(parent))
      return parent.arguments[0] === reference && parent.expression.getText().endsWith('Object.assign');
    if (
      !(ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) ||
      parent.expression !== reference
    )
      return false;
    const use = parent.parent;
    if (ts.isDeleteExpression(use) || ts.isPrefixUnaryExpression(use) || ts.isPostfixUnaryExpression(use)) return true;
    return (
      ts.isBinaryExpression(use) &&
      use.left === parent &&
      use.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      use.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    );
  });
}

function optionValue(options: ObjectLiteralExpression, name: string): Expression | undefined {
  const property = findProperty(options, name);
  if (!property) return;
  return ts.isPropertyAssignment(property) ? property.initializer : property.name;
}

function isArgon2d(value: Expression, checker: CheckerAdapter) {
  const node = resolveConstant(value, checker);
  if (ts.isNumericLiteral(node)) return node.text === '0';
  const name = ts.isPropertyAccessExpression(node) ? node.name.text : ts.isIdentifier(node) ? node.text : undefined;
  return name?.toLowerCase() === 'argon2d';
}

function checkArgon2(call: CallExpression, module: string, context: SecurityRuleContext) {
  const options = optionsObject(call.arguments[1], context);
  if (!options) return;
  const algorithm = optionValue(options, module === 'argon2' ? 'type' : 'algorithm');
  if (algorithm && isArgon2d(algorithm, context.checker))
    context.report(
      algorithm,
      ruleId,
      'argon2d is open to side-channel attacks when it hashes passwords. Use argon2id, the library default.',
    );
  const memoryNode = optionValue(options, 'memoryCost');
  const timeNode = optionValue(options, 'timeCost');
  const reported = memoryNode ?? timeNode;
  if (!reported) return;
  const defaults = argon2Defaults[module];
  const memoryCost = memoryNode ? numericValue(memoryNode, context.checker) : defaults.memoryCost;
  const timeCost = timeNode ? numericValue(timeNode, context.checker) : defaults.timeCost;
  if (timeCost === undefined) return;
  if (!Number.isInteger(timeCost) || timeCost < 1) {
    context.report(reported, ruleId, 'argon2 timeCost must be a positive integer. Set a valid number of passes.');
    return;
  }
  if (memoryCost === undefined) return;
  const minimum = configuredMinimums(context).argon2MemoryCost;
  const tableMemory = owaspArgon2MemoryByTimeCost[Math.min(timeCost, owaspArgon2MemoryByTimeCost.length) - 1];
  const required = Math.ceil((tableMemory * minimum) / defaultMinimumArgon2MemoryCost);
  if (memoryCost >= required) return;
  context.report(
    reported,
    ruleId,
    `argon2 memoryCost ${memoryCost} KiB with timeCost ${timeCost} is below the ${required} KiB that time cost needs, so each password guess is cheap on a GPU. Use at least ${minimum} KiB with timeCost ${baselineArgon2TimeCost}, or more memory for fewer passes.`,
  );
}

function checkPbkdf2(call: CallExpression, context: SecurityRuleContext) {
  const iterationsNode = call.arguments[pbkdf2IterationsIndex];
  const digestNode =
    call.arguments[pbkdf2DigestIndex] && resolveConstant(call.arguments[pbkdf2DigestIndex], context.checker);
  if (!iterationsNode || !digestNode || !ts.isStringLiteralLike(digestNode)) return;
  const digest = digestNode.text.toLowerCase().replace('-', '');
  if (digest === 'md5' || digest === 'ripemd160') {
    context.report(
      digestNode,
      ruleId,
      'Use PBKDF2 with SHA-256 and an appropriate work factor instead of this legacy digest.',
    );
    return;
  }
  const tableIterations = owaspPbkdf2Iterations[digest];
  const iterations = numericValue(iterationsNode, context.checker);
  if (tableIterations === undefined || iterations === undefined) return;
  const minimum = configuredMinimums(context).pbkdf2Iterations;
  const required = Math.ceil((tableIterations * minimum) / owaspPbkdf2Iterations[baselinePbkdf2Digest]);
  if (iterations >= required) return;
  context.report(
    iterationsNode,
    ruleId,
    `PBKDF2 with ${digest} and ${iterations} iterations is below the minimum of ${required} for a password, so each guess is cheap. Use at least ${required} iterations, or argon2id.`,
  );
}

// Only a cost the code spells out is judged: Node's default cost (N=16384) is left alone.
function checkScrypt(call: CallExpression, context: SecurityRuleContext) {
  const options = optionsObject(call.arguments[scryptOptionsIndex], context);
  const costNode = options && (optionValue(options, 'N') ?? optionValue(options, 'cost'));
  if (!costNode) return;
  const cost = numericValue(costNode, context.checker);
  if (cost === undefined) return;
  const minimum = configuredMinimums(context).scryptCost;
  if (cost >= minimum) return;
  context.report(
    costNode,
    ruleId,
    `scrypt cost N=${cost} is below the minimum of ${minimum} for a password, so each guess is cheap. Use N of at least ${minimum} and pass \`maxmem\` above 128 × N × block size, since Node's 32 MiB default only fits N up to 16384 at block size 8.`,
  );
}

function checkWeakHashParameters(call: CallExpression, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, ['argon2', 'pbkdf2', 'scrypt'])) return;
  if (underTestEnvironmentBranch(call, context.checker)) return;
  const argon2Function = libraryFunction(call, context, argon2Modules);
  if (argon2Function && argon2HashFunctions.has(argon2Function)) {
    const module = libraryInfo(call, context)?.module;
    if (module) checkArgon2(call, module, context);
    return;
  }
  const cryptoFunction = libraryFunction(call, context, ['crypto']);
  // PBKDF2 and scrypt also derive encryption keys, so only a password-named input is judged.
  if (!cryptoFunction || !call.arguments[0] || !containsPasswordName(call.arguments[0])) return;
  if (cryptoFunction === 'pbkdf2' || cryptoFunction === 'pbkdf2Sync') checkPbkdf2(call, context);
  else if (cryptoFunction === 'scrypt' || cryptoFunction === 'scryptSync') checkScrypt(call, context);
}

export { checkWeakHashParameters };
