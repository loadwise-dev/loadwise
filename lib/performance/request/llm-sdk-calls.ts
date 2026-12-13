import { ts } from '../../shared/analysis/compiler.js';
import { modulePathOf } from '../analysis/call-syntax.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type {
  CallExpression,
  Expression,
  NewExpression,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

// The output-cap checks for LLM SDKs other than OpenAI. The call-site name only filters cheaply; the
// package that declares the resolved signature decides, and only when the installed types declare the
// cap key, so the message names a key the project can set.

const RULE_ID = 'llm-call-without-max-tokens';

interface SdkCall {
  packageName: string;
  label: string;
  // The function or method names, or the class names for constructors.
  names: readonly string[];
  // The class that declares the method, when the method name alone is too common.
  owners?: readonly string[];
  // Keys that cap the output, in the order the message prefers; the first one the types declare is named.
  capKeys: readonly string[];
  // The options member that holds the cap (`config` for @google/genai).
  nestedIn?: string;
  // Options members that can carry a cap or a default under another name.
  indirectKeys?: readonly string[];
  // Whether the `model` option can bring a default cap with it (Vercel AI middleware).
  modelMayCarryCap?: boolean;
}

const SDK_CALLS: readonly SdkCall[] = [
  {
    packageName: 'ai',
    label: 'Vercel AI SDK',
    names: ['generateText', 'streamText', 'generateObject', 'streamObject'],
    // v5 renamed maxTokens to maxOutputTokens; the installed types decide which one the message names.
    capKeys: ['maxOutputTokens', 'maxTokens'],
    indirectKeys: ['providerOptions', 'providerMetadata'],
    modelMayCarryCap: true,
  },
  {
    packageName: '@google/genai',
    label: 'Google GenAI',
    names: ['generateContent', 'generateContentStream'],
    owners: ['Models'],
    capKeys: ['maxOutputTokens'],
    nestedIn: 'config',
  },
  {
    packageName: '@mistralai/mistralai',
    label: 'Mistral',
    names: ['complete', 'stream'],
    owners: ['Chat'],
    capKeys: ['maxTokens'],
  },
  { packageName: 'cohere-ai', label: 'Cohere', names: ['chat', 'chatStream'], capKeys: ['maxTokens'] },
];
const SDK_METHODS = new Set(SDK_CALLS.flatMap(({ names }) => names));

// LangChain chat models take the cap in the constructor. ChatAnthropic is left out: it defaults to a cap.
const LANGCHAIN_MODELS: readonly SdkCall[] = [
  {
    packageName: '@langchain/openai',
    label: 'LangChain ChatOpenAI',
    names: ['ChatOpenAI'],
    capKeys: ['maxTokens', 'maxCompletionTokens'],
    indirectKeys: ['modelKwargs'],
  },
  {
    packageName: '@langchain/google-genai',
    label: 'LangChain ChatGoogleGenerativeAI',
    names: ['ChatGoogleGenerativeAI'],
    capKeys: ['maxOutputTokens'],
  },
  {
    packageName: '@langchain/mistralai',
    label: 'LangChain ChatMistralAI',
    names: ['ChatMistralAI'],
    capKeys: ['maxTokens'],
    indirectKeys: ['modelKwargs'],
  },
];
const LANGCHAIN_CLASSES = new Set(LANGCHAIN_MODELS.flatMap(({ names }) => names));
const CAP_LIKE_KEY = /^max.*tokens$/i;

// `undefined` and `void 0` are dropped on serialization and `null` is the API's "no limit", so none
// caps the output. Unlike staticFalsy, `0`, `false` and `''` count as set: they are sent and rejected.
function isUnsetValue(property: ObjectLiteralElementLike, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAssignment(property)) return false;
  const value = unwrapExpression(property.initializer);
  return (
    value.kind === ts.SyntaxKind.NullKeyword ||
    ts.isVoidExpression(value) ||
    isUnshadowedGlobal(value, 'undefined', checker)
  );
}

// True when every output cap is known to be absent or unset where the last write decides. A spread
// of a non-literal or a dynamic computed key may carry the cap from elsewhere, so those calls stay quiet.
function lacksOutputCap(options: ObjectLiteralExpression, checker: CheckerAdapter, keys: readonly string[]): boolean {
  return keys.every((key) => {
    const property = effectiveProperty(options, key, { guardSpreadGetters: true });
    return property === undefined || (property !== 'unknown' && isUnsetValue(property, checker));
  });
}

function packageOf(modulePath: string): string {
  const [scope, name] = modulePath.split('/');
  return scope.startsWith('@') ? `${scope}/${name}` : scope;
}

function calleeName(expression: Expression): string | undefined {
  const callee = unwrapExpression(expression);
  return ts.isIdentifier(callee) ? callee.text : staticMemberName(callee);
}

// The declared name: `generateContent: (params) => ...` declares a function type under a property.
function declaredName(declaration: Node): string | undefined {
  const parent = declaration.parent;
  const named =
    ts.isFunctionDeclaration(declaration) || ts.isMethodDeclaration(declaration) || ts.isMethodSignature(declaration)
      ? declaration
      : ts.isFunctionTypeNode(declaration) && (ts.isPropertyDeclaration(parent) || ts.isPropertySignature(parent))
        ? parent
        : undefined;
  return named?.name && staticPropertyName(named.name);
}

function ownerName(declaration: Node): string | undefined {
  const owner = ts.findAncestor(declaration.parent, (node) => ts.isClassLike(node) || ts.isInterfaceDeclaration(node));
  return owner?.name?.text;
}

// Optional parameters and members are contextually typed `T | undefined`.
function contextualType(node: Expression, checker: CheckerAdapter): TypeAdapter | undefined {
  const type = checker.getContextualType(node);
  return type && checker.getNonNullableType(type);
}

function propertyType(type: TypeAdapter | undefined, key: string, checker: CheckerAdapter) {
  const declaration = type?.getProperty(key)?.valueDeclaration;
  return declaration && checker.getNonNullableType(checker.getTypeAtLocation(declaration));
}

// The cap keys the options type declares, in the library's preferred order.
function declaredCapKeys(type: TypeAdapter | undefined, sdk: SdkCall): string[] {
  return type ? sdk.capKeys.filter((key) => type.getProperty(key) !== undefined) : [];
}

const PRIMITIVE_FLAGS =
  ts.TypeFlags.StringLike |
  ts.TypeFlags.NumberLike |
  ts.TypeFlags.BooleanLike |
  ts.TypeFlags.BigIntLike |
  ts.TypeFlags.EnumLike |
  ts.TypeFlags.Null |
  ts.TypeFlags.Undefined;

// A value of primitive type cannot carry a nested cap; an object, `any` or `unknown` value can.
function isPrimitiveValue(expression: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(expression);
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.length > 0 && members.every((member) => (member.flags & PRIMITIVE_FLAGS) !== 0);
}

// True when `expression` is an object literal tree with no cap-like key whose other values are primitive,
// so it cannot set the cap.
function provablyCapFree(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (!ts.isObjectLiteralExpression(value)) return false;
  return value.properties.every((property) => {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return false;
    const name = staticPropertyName(property.name);
    if (name === undefined || CAP_LIKE_KEY.test(name)) return false;
    const initializer = ts.isPropertyAssignment(property) ? unwrapExpression(property.initializer) : property.name;
    return ts.isObjectLiteralExpression(initializer)
      ? provablyCapFree(initializer, checker)
      : isPrimitiveValue(initializer, checker);
  });
}

function indirectKeysAreCapFree(
  options: ObjectLiteralExpression,
  keys: readonly string[],
  checker: CheckerAdapter,
): boolean {
  return keys.every((key) => {
    const property = effectiveProperty(options, key, { guardSpreadGetters: true });
    if (property === undefined) return true;
    return (
      property !== 'unknown' && ts.isPropertyAssignment(property) && provablyCapFree(property.initializer, checker)
    );
  });
}

// A model id string or a provider factory call such as `openai('gpt-4o')` brings no default cap.
// `wrapLanguageModel` and middleware can, and so can anything this check cannot see into.
function isPlainModel(expression: Expression, checker: CheckerAdapter, followConst = true): boolean {
  const model = unwrapExpression(expression);
  if (ts.isStringLiteralLike(model)) return true;
  if (followConst && ts.isIdentifier(model)) {
    const initializer = constInitializer(model, checker);
    return initializer !== undefined && isPlainModel(initializer, checker, false);
  }
  if (!ts.isCallExpression(model)) return false;
  const declaration = checker.getResolvedSignature(model)?.declaration;
  const modulePath = declaration && modulePathOf(declaration);
  return modulePath !== undefined && modulePath.startsWith('@ai-sdk/');
}

function hasPlainModel(options: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  const property = effectiveProperty(options, 'model', { guardSpreadGetters: true });
  if (property === undefined || property === 'unknown') return false;
  if (ts.isShorthandPropertyAssignment(property)) return isPlainModel(property.name, checker);
  return ts.isPropertyAssignment(property) && isPlainModel(property.initializer, checker);
}

// The options literal that holds the cap, or undefined when it cannot be read. `null` means the
// nested member is absent, so nothing sets the cap.
function capHolder(options: ObjectLiteralExpression, sdk: SdkCall): ObjectLiteralExpression | null | undefined {
  if (!sdk.nestedIn) return options;
  const property = effectiveProperty(options, sdk.nestedIn, { guardSpreadGetters: true });
  if (property === undefined) return null;
  if (property === 'unknown' || !ts.isPropertyAssignment(property)) return;
  const nested = unwrapExpression(property.initializer);
  return ts.isObjectLiteralExpression(nested) ? nested : undefined;
}

// The key to name in the report, or undefined when the call may set a cap or the types do not
// accept one.
function missingCapKey(options: ObjectLiteralExpression, sdk: SdkCall, checker: CheckerAdapter): string | undefined {
  if (sdk.indirectKeys && !indirectKeysAreCapFree(options, sdk.indirectKeys, checker)) return;
  if (sdk.modelMayCarryCap && !hasPlainModel(options, checker)) return;
  const holder = capHolder(options, sdk);
  if (holder === undefined || (holder && !lacksOutputCap(holder, checker, sdk.capKeys))) return;
  const optionsType = contextualType(options, checker);
  const capType = sdk.nestedIn
    ? holder
      ? contextualType(holder, checker)
      : propertyType(optionsType, sdk.nestedIn, checker)
    : optionsType;
  const [key] = declaredCapKeys(capType, sdk);
  if (!key) return;
  return sdk.nestedIn ? `${sdk.nestedIn}.${key}` : key;
}

function report(node: Node, sdk: SdkCall, key: string, context: PerformanceRuleContext) {
  context.report(
    node,
    RULE_ID,
    `This ${sdk.label} call sets no output token limit, so a long or runaway completion is billed in full and holds the request open. Set \`${key}\` to a limit the feature can justify.`,
  );
}

function sdkOf(declaration: Node | undefined): SdkCall | undefined {
  const modulePath = declaration && modulePathOf(declaration);
  const name = declaration && declaredName(declaration);
  if (!modulePath || !name) return;
  const packageName = packageOf(modulePath);
  return SDK_CALLS.find(
    (sdk) =>
      sdk.packageName === packageName &&
      sdk.names.includes(name) &&
      (!sdk.owners || sdk.owners.includes(ownerName(declaration) ?? '')),
  );
}

function checkSdkCall(call: CallExpression, options: ObjectLiteralExpression, context: PerformanceRuleContext): void {
  const name = calleeName(call.expression);
  if (!name || !SDK_METHODS.has(name)) return;
  const sdk = sdkOf(context.checker.getResolvedSignature(call)?.declaration);
  const key = sdk && missingCapKey(options, sdk, context.checker);
  if (sdk && key) report(call, sdk, key, context);
}

// `new ChatOpenAI()` passes no options, so the first cap key the constructor declares is missing.
function constructorCapKey(node: NewExpression, sdk: SdkCall, checker: CheckerAdapter): string | undefined {
  const declaration = checker.getResolvedSignature(node)?.declaration;
  const parameter = declaration && ts.isFunctionLike(declaration) ? declaration.parameters[0] : undefined;
  if (!parameter) return;
  return declaredCapKeys(checker.getNonNullableType(checker.getTypeAtLocation(parameter)), sdk)[0];
}

function checkLangChainModel(node: NewExpression, context: PerformanceRuleContext): void {
  const name = calleeName(node.expression);
  if (!name || !LANGCHAIN_CLASSES.has(name)) return;
  const argument = node.arguments?.[0];
  const options = argument && unwrapExpression(argument);
  if (options && !ts.isObjectLiteralExpression(options)) return;
  // The constructed type decides, so a subclass declared elsewhere or a local look-alike stays quiet.
  const sdk = LANGCHAIN_MODELS.find(({ packageName, names }) => context.isPackageType(node, [packageName], names));
  if (!sdk) return;
  const key = options ? missingCapKey(options, sdk, context.checker) : constructorCapKey(node, sdk, context.checker);
  if (key) report(node, sdk, key, context);
}

export { checkLangChainModel, checkSdkCall, lacksOutputCap };
