// weak-password-hash, parameter half: a password hashing function (argon2, PBKDF2, scrypt) whose
// work factors are set below the OWASP Password Storage Cheat Sheet minimums.
import { ts } from '../../performance/engine/compiler.js';
import { relativeToBase } from '../../shared/project-root.js';
import { fileMentions, findProperty, hasSpread, libraryFunction, libraryInfo, resolveConstant } from './shared.js';
import { containsPasswordName, literalCost, underTestEnvironmentBranch } from './hashing.js';
import type { CallExpression, Expression, ObjectLiteralExpression } from 'typescript';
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
// 2^15 is the largest N that fits Node's default 32 MiB `maxmem` at block size 8.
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
function optionsObject(argument: Expression | undefined, checker: CheckerAdapter) {
  const node = argument && resolveConstant(argument, checker);
  return node && ts.isObjectLiteralExpression(node) && !hasSpread(node) ? node : undefined;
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
  const options = optionsObject(call.arguments[1], context.checker);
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
  if (memoryCost === undefined || timeCost === undefined || timeCost < 1) return;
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

function checkScrypt(call: CallExpression, context: SecurityRuleContext) {
  const options = optionsObject(call.arguments[scryptOptionsIndex], context.checker);
  const costNode = options && (optionValue(options, 'N') ?? optionValue(options, 'cost'));
  const cost = costNode && numericValue(costNode, context.checker);
  if (!costNode || cost === undefined) return;
  const minimum = configuredMinimums(context).scryptCost;
  if (cost >= minimum) return;
  context.report(
    costNode,
    ruleId,
    `scrypt cost N=${cost} is below the minimum of ${minimum} for a password, so each guess is cheap. Use N of at least ${minimum} and raise \`maxmem\` when N times the block size needs more than 32 MiB.`,
  );
}

function checkWeakHashParameters(call: CallExpression, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, ['argon2', 'pbkdf2', 'scrypt'])) return;
  if (underTestEnvironmentBranch(call)) return;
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
