// `command-injection`: a value reaches a command line that a shell parses. `exec` always uses a
// shell; `spawn`,
// `execFile`, execa and cross-spawn only with a `shell` option or an explicit `sh -c`. Argument
// injection into a fixed executable is out of scope. The execa and zx `$` templates are in
// command-template.ts.
import { ts } from '../../shared/analysis/compiler.js';
import { staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom, isRequireCall, moduleName } from '../bindings.js';
import { analyzeFragment } from '../../performance/datastores/pg-fragments.js';
import { operandsOf } from '../pg-identifier-guards.js';
import { reportTraced, calledExport, initializerOf, fieldWritesOf, positionalArguments } from './shared.js';
import { isGuardedOutputToken } from './shell-output-guard.js';
import type { CallExpression, Expression, Node, ObjectLiteralExpression } from 'typescript';
import type { LibraryCall, SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'command-injection';
const untracedReason =
  'The interpolated value is a parameter with no traced caller; confirm no caller passes request data.';
const shellCommands = new Set(['exec', 'execSync']);
const spawnCommands = new Set(['spawn', 'spawnSync', 'execFile', 'execFileSync']);
const execaCommands = new Set(['execaCommand', 'execaCommandSync', 'command', 'commandSync']);
const execaSpawns = new Set(['execa', 'execaSync', 'default', 'sync']);
// cross-spawn 7 exports `spawn` itself (`default`, or `*` when required) with `.spawn` and `.sync`; 8
// exports `spawn` and `spawnSync`.
const crossSpawns = new Set(['default', '*', 'spawn', 'sync', 'spawnSync']);
const spawnMethods = new Set([...spawnCommands, ...execaSpawns, ...crossSpawns]);
const allCommandMethods = new Set([...shellCommands, ...execaCommands, ...spawnMethods]);
const posixShells = /^(?:(?:\/usr)?\/bin\/)?(?:sh|bash|zsh|dash|ksh)$/i;
const cmdShells = /^cmd(?:\.exe)?$/i;
const powerShells = /^(?:powershell|pwsh)(?:\.exe)?$/i;
const posixShortFlags = /^-[a-z]+$/i;
const cmdFlag = /^\/[ck]$/i;
// PowerShell matches its switches case-insensitively and by prefix: `-c`, `-Com`, `-COMMAND`.
const powerShellFlag = /^(?:--?|\/)c(?:o(?:m(?:m(?:a(?:n(?:d)?)?)?)?)?)?$/i;

// How `program` takes a script: the flag before it, and whether the script is only the next
// argument (POSIX shells pass the rest as `$0`, `$1`, ...) or the rest of the command line (cmd and
// PowerShell join every later argument into the command).
type ShellProgram = { isFlag: (text: string) => boolean; takesRest: boolean };

function shellProgram(program: string): ShellProgram | undefined {
  program = program.split(/[\\/]/).at(-1) ?? program;
  if (posixShells.test(program))
    return { isFlag: (text) => text.includes('c') && posixShortFlags.test(text), takesRest: false };
  if (cmdShells.test(program)) return { isFlag: (text) => cmdFlag.test(text), takesRest: true };
  if (powerShells.test(program))
    return {
      isFlag: (text) => powerShellFlag.test(text) || /^-(?:e|ec|enc|encodedcommand)$/i.test(text),
      takesRest: true,
    };
}

function message(label: string) {
  return `\`${label}\` reaches a shell command line, so shell metacharacters in it run as commands. Call \`execFile\`/\`spawn\` without \`shell\` and pass the value as an array element.`;
}

// `exec`, or the function `promisify(exec)` returned, as the child_process export name.
function childProcessExport(call: CallExpression, context: SecurityRuleContext): string | undefined {
  const library = context.libraryCall(call);
  if (library?.module === 'child_process') return calledExport(library);
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isIdentifier(callee)) return;
  const initializer = initializerOf(callee, context.checker);
  if (!initializer || !ts.isCallExpression(initializer)) return;
  const wrapper = context.libraryCall(initializer);
  if (wrapper?.module !== 'util' || calledExport(wrapper) !== 'promisify') return;
  const wrapped = initializer.arguments[0] && ts.skipOuterExpressions(initializer.arguments[0]);
  if (!wrapped) return;
  const binding = ts.isIdentifier(wrapped)
    ? importedFrom(wrapped, context.checker)
    : ts.isPropertyAccessExpression(wrapped) && ts.isIdentifier(wrapped.expression)
      ? { ...importedFrom(wrapped.expression, context.checker), exported: wrapped.name.text }
      : undefined;
  return binding?.module === 'child_process' ? binding.exported : undefined;
}

// An options object written inline or held in a `const`, also behind `const options = base`.
function objectLiteralOf(
  expression: Expression,
  context: SecurityRuleContext,
  visited = new Set<Node>(),
): ObjectLiteralExpression | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isObjectLiteralExpression(value)) return value;
  if (!ts.isIdentifier(value) || visited.has(value)) return;
  visited.add(value);
  const initializer = initializerOf(value, context.checker);
  return initializer && objectLiteralOf(initializer, context, visited);
}

function optionsOf(args: readonly Expression[], context: SecurityRuleContext) {
  for (let index = args.length - 1; index >= 1; index -= 1)
    if (objectLiteralOf(args[index], context)) return args[index];
  return undefined;
}

function isShellValue(expression: Expression, context: SecurityRuleContext) {
  let value = ts.skipOuterExpressions(expression);
  const seen = new Set<Node>();
  while (ts.isIdentifier(value)) {
    const initializer = initializerOf(value, context.checker);
    if (!initializer || seen.has(initializer)) return false;
    seen.add(initializer);
    value = initializer;
  }
  return value.kind === ts.SyntaxKind.TrueKeyword || (ts.isStringLiteralLike(value) && value.text.length > 0);
}

// The `shell` setting of an options value: true for `{ shell: true }` or `{ shell: '/bin/bash' }`,
// false when set to anything else, undefined when the options do not set it. A later property,
// spread or `options.shell = ...` write overrides an earlier one. A write after `before` (the
// analyzed call, or the spread that copies the value) is ignored when it runs in the same function,
// and disables the setting when it sits in another function, since source order is not execution
// order there. A write to an unresolved name may have set `shell`, so it disables the setting too. `resolving` holds the values on the current path, so a cycle stops without
// hiding a value spread twice.
function enclosingFunction(node: Node) {
  return ts.findAncestor(node, (ancestor: Node) => ts.isFunctionLike(ancestor) || ts.isSourceFile(ancestor));
}

function shellSetting(
  expression: Expression,
  context: SecurityRuleContext,
  resolving: Set<Node>,
  before: Node,
): boolean | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (resolving.has(value)) return false;
  resolving.add(value);
  try {
    if (ts.isObjectLiteralExpression(value)) return literalShellSetting(value, context, resolving);
    if (!ts.isIdentifier(value)) return false;
    const initializer = initializerOf(value, context.checker);
    let setting = initializer ? shellSetting(initializer, context, resolving, before) : false;
    for (const { name, assignment } of fieldWritesOf(value, context.checker)) {
      if (assignment.getStart() >= before.getStart()) {
        if (enclosingFunction(assignment) !== enclosingFunction(before)) setting = false;
        continue;
      }
      if (name === 'shell')
        setting =
          assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken && isShellValue(assignment.right, context);
      else if (name === undefined) setting = false;
    }
    return setting;
  } finally {
    resolving.delete(value);
  }
}

function literalShellSetting(
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  resolving: Set<Node>,
): boolean | undefined {
  let setting: boolean | undefined;
  for (const property of options.properties) {
    if (ts.isSpreadAssignment(property)) {
      setting = shellSetting(property.expression, context, resolving, property) ?? setting;
      continue;
    }
    const name = staticPropertyName(property.name);
    if (name === undefined || name === 'shell') {
      const value = ts.isPropertyAssignment(property)
        ? property.initializer
        : ts.isShorthandPropertyAssignment(property)
          ? property.name
          : undefined;
      setting = name === 'shell' && value !== undefined && isShellValue(value, context);
    }
  }
  return setting;
}

function shellEnabled(options: Expression, context: SecurityRuleContext) {
  return shellSetting(options, context, new Set(), options) === true;
}

function usesShell(args: readonly Expression[], context: SecurityRuleContext) {
  const options = optionsOf(args, context);
  return options !== undefined && shellEnabled(options, context);
}

function argumentList(args: readonly Expression[], context: SecurityRuleContext) {
  const value = args[1] && ts.skipOuterExpressions(args[1]);
  const list = value && ts.isIdentifier(value) ? initializerOf(value, context.checker) : value;
  return list && ts.isArrayLiteralExpression(list) ? list : undefined;
}

// The script of `spawn('sh', ['-c', script])`, or every argument after `cmd /c`.
function shellScript(args: readonly Expression[], context: SecurityRuleContext): (Expression | undefined)[] {
  const program = args[0] && ts.skipOuterExpressions(args[0]);
  const shell = program && ts.isStringLiteralLike(program) ? shellProgram(program.text) : undefined;
  const list = shell && argumentList(args, context);
  if (!shell || !list) return [];
  const flag = list.elements.findIndex((element) => ts.isStringLiteralLike(element) && shell.isFlag(element.text));
  if (flag < 0) return [];
  return shell.takesRest ? list.elements.slice(flag + 1) : [list.elements[flag + 1]];
}

// `const spawn = require('cross-spawn').spawn`, which the import tier does not follow.
function requiredMember(call: CallExpression, context: SecurityRuleContext): LibraryCall | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  const initializer = ts.isIdentifier(callee) ? initializerOf(callee, context.checker) : undefined;
  if (!initializer || !ts.isPropertyAccessExpression(initializer)) return;
  const owner = ts.skipOuterExpressions(initializer.expression);
  if (!isRequireCall(owner)) return;
  return {
    module: moduleName(owner.arguments[0].text),
    exported: initializer.name.text,
    method: undefined,
    tier: 'import',
  };
}

function isSpawn(module: string | undefined, name: string) {
  return (
    (module === 'child_process' && spawnCommands.has(name)) ||
    (module === 'execa' && execaSpawns.has(name)) ||
    (module === 'cross-spawn' && crossSpawns.has(name))
  );
}

// The expressions a shell parses for this call.
function shellInputs(call: CallExpression, context: SecurityRuleContext): (Expression | undefined)[] {
  if (!call.arguments.length) return [];
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee) && !allCommandMethods.has(callee.name.text)) return [];
  const exported = childProcessExport(call, context);
  const library = exported ? undefined : (context.libraryCall(call) ?? requiredMember(call, context));
  const name = exported ?? calledExport(library);
  const module = exported ? 'child_process' : library?.module;
  // `exec(...['echo fixed', options])` runs only the first element.
  const args = positionalArguments(call.arguments);
  if (module === 'shelljs' && name === 'exec') return [args[0]];
  if (name === undefined) return [];
  if (module === 'execa' && execaCommands.has(name)) return [args[0]];
  if (module === 'child_process' && shellCommands.has(name)) return [args[0]];
  if (!isSpawn(module, name)) return [];
  if (usesShell(args, context)) {
    const list = argumentList(args, context);
    return [args[0], ...(list ? list.elements : [args[1]])];
  }
  return shellScript(args, context);
}

// An interpolated part that is a parameter no traced caller reaches.
function untracedPart(input: Expression, context: SecurityRuleContext) {
  const value = ts.skipOuterExpressions(input);
  const assembled =
    ts.isTemplateExpression(value) ||
    (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken);
  if (!assembled) return;
  return operandsOf(value).find(
    (part) => analyzeFragment(part, context.checker) === undefined && context.taint.isUntracedParameter(part),
  );
}

function hasDefaultShellArgument(argument: Expression): boolean {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return true;
  if (ts.isArrayLiteralExpression(value)) return value.elements.length === 0;
  if (!ts.isObjectLiteralExpression(value)) return false;
  return value.properties.every((property) => {
    if (!ts.isPropertyAssignment(property)) return false;
    const name = staticPropertyName(property.name);
    const initializer = ts.skipOuterExpressions(property.initializer);
    return (
      (name === 'shell' && initializer.kind === ts.SyntaxKind.TrueKeyword) ||
      (name === 'stdio' && ts.isStringLiteralLike(initializer))
    );
  });
}

// Reports `input` when request data or an untraced parameter reaches it; `isGuarded` can excuse a traced value.
function reportShellInput(input: Expression, context: SecurityRuleContext, isGuarded = () => false) {
  const trace = context.taint.trace(input, 'shell');
  if (trace) {
    if (!isGuarded()) reportTraced(context, input, ruleId, message(trace.label), trace);
    return;
  }
  const parameter = untracedPart(input, context);
  if (parameter) context.report(input, ruleId, message(parameter.getText()), untracedReason);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  for (const argument of shellInputs(call, context)) {
    // `exec(...[command])` runs whatever the spread supplies.
    const input = argument && ts.isSpreadElement(argument) ? argument.expression : argument;
    if (!input) continue;
    reportShellInput(
      input,
      context,
      () =>
        call.arguments[0] === input &&
        isGuardedOutputToken(input, call, context.checker) &&
        childProcessExport(call, context) !== undefined &&
        call.arguments.slice(1).every(hasDefaultShellArgument),
    );
  }
}

function checkExecutable(call: CallExpression, context: SecurityRuleContext) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee) && !spawnMethods.has(callee.name.text)) return;
  const exported = childProcessExport(call, context);
  const binding = exported ? undefined : context.libraryCall(call);
  const name = exported ?? calledExport(binding);
  const module = exported ? 'child_process' : binding?.module;
  if (name === undefined || !isSpawn(module, name)) return;
  const args = positionalArguments(call.arguments);
  const first = args[0];
  if (!first || ts.isSpreadElement(first) || usesShell(args, context)) return;

  reportExecutable(first, context);
}

export function reportExecutable(first: Expression, context: SecurityRuleContext) {
  const trace = context.taint.trace(first, 'executable');
  if (!trace) return;
  reportTraced(
    context,
    first,
    'request-selected-executable',
    'Request data selects the executable for a process launch. Resolve external choices to an explicit mapping of approved executables.',
    trace,
    'Review the executable selection boundary and any approved mapping not visible at this call.',
  );
}

export { check, checkExecutable, reportShellInput, shellEnabled, shellProgram };
