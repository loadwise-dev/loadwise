import { requireNative } from './native-runtime.js';
import { isSourceInput } from '../../shared/system/source-input.js';
import type {
  CallExpression,
  CompilerOptions,
  ElementAccessExpression,
  Identifier,
  NewExpression,
  Node,
  PropertyAccessExpression,
  SourceFile,
} from 'typescript';
import type {
  CheckerAdapter,
  ProgramAdapter,
  ResolvedSignature,
  SymbolAdapter,
  TypeAdapter,
} from '../../shared/types.js';
import type {
  AdaptedSymbol,
  AdaptedType,
  NativeProgram,
  NativeSignature,
  NativeSourceFile,
  NativeSymbol,
  NativeType,
} from '../types/native-typescript.js';
const { SyntaxKind } = requireNative('typescript/ast');
const { ObjectFlags } = requireNative('typescript/sync');
const { NODE_LEN, NODE_OFFSET_KIND, NODE_OFFSET_PARENT, HEADER_OFFSET_NODES } =
  requireNative('./dist/api/node/protocol.js');

// This table belongs to the vendored compiler paired with its exact native binary.
// Its preorder rows let us skip allocating JS nodes for unrelated syntax. The
// SDK accessor builds real parent links and reuses the same node objects as the checker.
const candidateKinds = new Set([
  SyntaxKind.CallExpression,
  SyntaxKind.NewExpression,
  SyntaxKind.ReturnStatement,
  SyntaxKind.TaggedTemplateExpression,
  SyntaxKind.BinaryExpression,
  SyntaxKind.PrefixUnaryExpression,
]);
const callKinds = new Set([SyntaxKind.CallExpression, SyntaxKind.NewExpression]);
const memberAccessKinds = new Set([SyntaxKind.PropertyAccessExpression, SyntaxKind.ElementAccessExpression]);

function isCallOrNew(node: Node): node is CallExpression | NewExpression {
  return callKinds.has(node.kind);
}

function isMemberAccess(node: Node): node is PropertyAccessExpression | ElementAccessExpression {
  return memberAccessKinds.has(node.kind);
}

const identifierKinds = new Set([SyntaxKind.Identifier]);

function isIdentifier(node: Node): node is Identifier {
  return node.kind === SyntaxKind.Identifier;
}

// Frontend and phase 5 entry points inspect these node kinds. Keep the visitor in compiler order.
const fullFileCandidateKinds = new Set([
  SyntaxKind.CallExpression,
  SyntaxKind.ImportDeclaration,
  SyntaxKind.JsxOpeningElement,
  SyntaxKind.JsxSelfClosingElement,
  SyntaxKind.ClassDeclaration,
  SyntaxKind.FunctionDeclaration,
  SyntaxKind.ArrowFunction,
  SyntaxKind.FunctionExpression,
  SyntaxKind.MethodDeclaration,
  SyntaxKind.ForStatement,
  SyntaxKind.ForOfStatement,
  SyntaxKind.ForInStatement,
  SyntaxKind.WhileStatement,
  SyntaxKind.DoStatement,
]);
const allCandidateKinds = new Set([...candidateKinds, ...fullFileCandidateKinds]);

function forEachSourceCandidate(
  sourceFile: NativeSourceFile,
  visit: (node: Node) => void,
  visitFullFileCandidate?: (node: Node) => void,
): void {
  if (!visitFullFileCandidate) return forEachNodeOfKinds(sourceFile, candidateKinds, visit);

  forEachNodeOfKinds(sourceFile, allCandidateKinds, (node) => {
    if (candidateKinds.has(node.kind)) visit(node);
    if (fullFileCandidateKinds.has(node.kind)) visitFullFileCandidate(node);
  });
}

function forEachNodeOfKinds(
  sourceFile: NativeSourceFile,
  kinds: ReadonlySet<number>,
  visit: (node: Node) => void,
): void {
  const view = sourceFile.view;
  const table = view.getUint32(HEADER_OFFSET_NODES, true);
  const count = sourceFile.nodes.length;
  let jsDocRoot = 0;
  for (let index = sourceFile.index + 1; index < count; index++) {
    const offset = table + index * NODE_LEN;
    if (jsDocRoot) {
      if (view.getUint32(offset + NODE_OFFSET_PARENT, true) >= jsDocRoot) continue;
      jsDocRoot = 0;
    }
    const kind = view.getUint32(offset + NODE_OFFSET_KIND, true);
    if (kind === SyntaxKind.JSDoc) jsDocRoot = index;
    else if (kinds.has(kind)) visit(sourceFile.getOrCreateNodeAtIndex(index));
  }
}

// The adapter attaches `nativeType` after building the plain-data object, so the assertion carries
// the added member into the type.
function defineNativeType(
  adapted: Omit<AdaptedType, 'nativeType'>,
  nativeType: NativeType,
): asserts adapted is AdaptedType {
  Object.defineProperty(adapted, 'nativeType', { value: nativeType });
}

function isAdaptedType(type: TypeAdapter): type is AdaptedType {
  return 'nativeType' in type;
}

function isAdaptedSymbol(symbol: SymbolAdapter): symbol is AdaptedSymbol {
  return 'resolveAlias' in symbol;
}

function isNativeSourceFile(sourceFile: SourceFile): sourceFile is NativeSourceFile {
  return 'getOrCreateNodeAtIndex' in sourceFile;
}

// One batch is one message to the native process; bounded chunks keep a large file's request size
// in check.
const requestBatchSize = 1000;

// The native adapter hands rules these in place of TypeScript's own symbols, types and nodes.
function adaptProgram(program: NativeProgram, options: CompilerOptions = {}): ProgramAdapter {
  const native = program.getProject().checker;
  const symbols = new WeakMap<NativeSymbol, AdaptedSymbol>();
  const types = new WeakMap<NativeType, AdaptedType>();
  const defaultLibraries = new WeakMap<SourceFile, boolean>();
  const nonNullableTypes = new WeakMap<NativeType, AdaptedType>();
  const awaitedTypes = new WeakMap<NativeType, AdaptedType | null>();
  const arrayTypeFlags = new WeakMap<NativeType, boolean>();
  const baseTypesCache = new WeakMap<NativeType, AdaptedType[]>();
  const typeArgumentsCache = new WeakMap<NativeType, AdaptedType[]>();
  const propertyLookups = new WeakMap<NativeType, Map<string, AdaptedSymbol | undefined>>();
  let toolingSources: SourceFile[] | undefined;

  function isDefaultLibrary(file: SourceFile): boolean {
    const known = defaultLibraries.get(file);
    if (known !== undefined) return known;
    const isDefault = program.getSourceFileMetadata(file.fileName).isDefaultLibrary;
    defaultLibraries.set(file, isDefault);
    return isDefault;
  }

  // Preserve symbol identity for binding comparisons. Native symbol IDs are
  // scoped by owner, and their declaration handles may refer to another file.
  function adaptSymbol(symbol: NativeSymbol): AdaptedSymbol;
  function adaptSymbol(symbol: NativeSymbol | undefined): AdaptedSymbol | undefined;
  function adaptSymbol(symbol: NativeSymbol | undefined): AdaptedSymbol | undefined {
    if (!symbol) return;
    const existing = symbols.get(symbol);
    if (existing) return existing;
    let resolvedDeclarations: Node[] | undefined;
    let resolvedValueDeclaration: Node | undefined;
    let valueDeclarationResolved = false;
    let resolvedAlias: { answer: AdaptedSymbol } | undefined;
    const adapted: AdaptedSymbol = {
      name: symbol.name,
      getName: () => symbol.name,
      flags: symbol.flags,
      resolveAlias() {
        resolvedAlias ??= { answer: adaptSymbol(native.getAliasedSymbol(symbol)) };
        return resolvedAlias.answer;
      },
      get declarations() {
        resolvedDeclarations ??= symbol.declarations.map((handle) => handle.resolve());
        return resolvedDeclarations;
      },
      get valueDeclaration() {
        if (!valueDeclarationResolved) {
          resolvedValueDeclaration = symbol.valueDeclaration?.resolve();
          valueDeclarationResolved = true;
        }
        return resolvedValueDeclaration;
      },
    };
    symbols.set(symbol, adapted);
    return adapted;
  }

  function adaptType(type: NativeType): AdaptedType {
    const existing = types.get(type);
    if (existing) return existing;
    let cachedTarget: AdaptedType | undefined;
    let targetResolved = false;
    let cachedAliasSymbol: AdaptedSymbol | undefined;
    let aliasResolved = false;
    let cachedTypes: AdaptedType[] | undefined;
    let cachedSymbol: AdaptedSymbol | undefined;
    let symbolResolved = false;
    let cachedProperties: (AdaptedSymbol | undefined)[] | undefined;
    let cachedCallSignatures: NativeSignature[] | undefined;
    const adapted: Omit<AdaptedType, 'nativeType'> = {
      flags: type.flags,
      value: type.value,
      isUnion: () => type.isUnionType(),
      isNumberLiteral: () => type.isNumberLiteralType(),
      isStringLiteral: () => type.isStringLiteralType(),
      isIntersection: () => type.isIntersectionType(),
      isClassOrInterface: () => type.isClassOrInterface(),
      objectFlags: type.objectFlags,
      get target() {
        if (!targetResolved) {
          const target = type.getTarget();
          cachedTarget = target && adaptType(target);
          targetResolved = true;
        }
        return cachedTarget;
      },
      get aliasSymbol() {
        if (!aliasResolved) {
          cachedAliasSymbol = adaptSymbol(type.getAliasSymbol());
          aliasResolved = true;
        }
        return cachedAliasSymbol;
      },
      getProperties: () => (cachedProperties ??= type.getProperties().map(adaptSymbol)),
      isUnionOrIntersection: () => type.isUnionType() || type.isIntersectionType(),
      get types() {
        cachedTypes ??= type.getTypes().map(adaptType);
        return cachedTypes;
      },
      getSymbol() {
        if (!symbolResolved) {
          cachedSymbol = adaptSymbol(type.getSymbol());
          symbolResolved = true;
        }
        return cachedSymbol;
      },
      getProperty: (name: string) => checker.getPropertyOfType(adapted, name),
      // Signatures stay native objects; rules only hand them back to getReturnTypeOfSignature.
      getCallSignatures: () => (cachedCallSignatures ??= type.getCallSignatures()),
    };
    // Kept out of enumeration so adapted types still look like plain data; type relation queries
    // need the original.
    defineNativeType(adapted, type);
    types.set(type, adapted);
    return adapted;
  }

  // Rules ask about the same nodes repeatedly; each answer is a synchronous IPC round trip and
  // stays valid for the lifetime of the program snapshot.
  function cachedLookup<Key extends object, Answer>(query: (node: Key) => Answer): (node: Key) => Answer {
    const answers = new WeakMap<Key, { answer: Answer }>();
    return (node: Key) => {
      const cached = answers.get(node);
      if (cached) return cached.answer;
      const computed = { answer: query(node) };
      answers.set(node, computed);
      return computed.answer;
    };
  }

  // Types the adapter handed out carry their native type; the shared surface only promises
  // `TypeAdapter`.
  function nativeTypeOf(type: TypeAdapter): NativeType {
    if (!isAdaptedType(type)) throw new Error('Expected a type adapted by the native checker.');
    return type.nativeType;
  }

  function adaptSignature(signature: NativeSignature | undefined): ResolvedSignature | undefined {
    return signature && { declaration: signature.declaration?.resolve() };
  }

  // Rules resolve nearly every call in a file, so the first request for a file resolves all of its
  // calls in one batched round trip.
  const signatures = new WeakMap<Node, ResolvedSignature | undefined>();
  const resolvedFiles = new WeakSet<SourceFile>();
  function resolveFileCalls(sourceFile: NativeSourceFile): void {
    resolvedFiles.add(sourceFile);
    const calls: Node[] = [];
    forEachNodeOfKinds(sourceFile, callKinds, (call) => {
      if (!signatures.has(call)) calls.push(call);
    });
    if (!calls.length) return;
    for (let offset = 0; offset < calls.length; offset += requestBatchSize) {
      const slice = calls.slice(offset, offset + requestBatchSize);
      const resolved = native.project.api.batch(...slice.map((call) => native.getResolvedSignature.gen(call)));
      slice.forEach((call, index) => signatures.set(call, adaptSignature(resolved[index])));
    }
  }

  // Rules look up the callee of nearly every call and the receiver of many method calls, one round
  // trip each, so the first symbol request for a file resolves all of those identifiers in batches.
  const symbolAnswers = new WeakMap<Node, { answer: AdaptedSymbol | undefined }>();
  function resolveSymbols(nodes: readonly Node[]): void {
    const pending = nodes.filter((node) => !symbolAnswers.has(node));
    for (let offset = 0; offset < pending.length; offset += requestBatchSize) {
      const slice = pending.slice(offset, offset + requestBatchSize);
      const symbols = native.getSymbolAtLocation(slice);
      slice.forEach((node, index) => symbolAnswers.set(node, { answer: adaptSymbol(symbols[index]) }));
    }
  }
  const filesWithCalleeSymbols = new WeakSet<SourceFile>();
  function resolveFileCallees(sourceFile: NativeSourceFile): void {
    filesWithCalleeSymbols.add(sourceFile);
    const identifiers: Node[] = [];
    forEachNodeOfKinds(sourceFile, callKinds, (call) => {
      if (!isCallOrNew(call)) return;
      const target = isMemberAccess(call.expression) ? call.expression.expression : call.expression;
      if (target.kind === SyntaxKind.Identifier) identifiers.push(target);
    });
    resolveSymbols(identifiers);
  }

  // Rules also follow every use of a binding by name, one round trip per identifier, so a miss
  // resolves the file's other identifiers of that name in the same batch. Each name is batched once.
  const unresolvedNamesByFile = new WeakMap<SourceFile, Map<string, Node[]>>();
  function resolveIdentifiersNamed(sourceFile: NativeSourceFile, name: string): void {
    let byName = unresolvedNamesByFile.get(sourceFile);
    if (!byName) {
      const named = new Map<string, Node[]>();
      forEachNodeOfKinds(sourceFile, identifierKinds, (identifier) => {
        if (!isIdentifier(identifier)) return;
        const sameName = named.get(identifier.text);
        if (sameName) sameName.push(identifier);
        else named.set(identifier.text, [identifier]);
      });
      byName = named;
      unresolvedNamesByFile.set(sourceFile, byName);
    }
    const identifiers = byName.get(name);
    if (!identifiers) return;
    byName.delete(name);
    resolveSymbols(identifiers);
  }

  const checker: CheckerAdapter = {
    isDefaultLibrary,
    getResolvedSignature(node: Node) {
      if (!signatures.has(node)) {
        const sourceFile = node.getSourceFile();
        if (callKinds.has(node.kind) && !resolvedFiles.has(sourceFile) && isNativeSourceFile(sourceFile))
          resolveFileCalls(sourceFile);
        if (!signatures.has(node)) signatures.set(node, adaptSignature(native.getResolvedSignature(node)));
      }
      return signatures.get(node);
    },
    getTypeAtLocation: cachedLookup((node: Node) => adaptType(native.getTypeAtLocation(node))),
    getReturnTypeOfSignature: cachedLookup((signature) => adaptType(native.getReturnTypeOfSignature(signature))),
    getAwaitedTypeAtLocation(node: Node) {
      return checker.getAwaitedType(checker.getTypeAtLocation(node));
    },
    getContextualType: cachedLookup((node) => {
      const type = native.getContextualType(node);
      return type && adaptType(type);
    }),
    getSymbolAtLocation(node: Node) {
      let cached = symbolAnswers.get(node);
      if (!cached) {
        const sourceFile = node.getSourceFile();
        if (!filesWithCalleeSymbols.has(sourceFile) && isNativeSourceFile(sourceFile)) {
          resolveFileCallees(sourceFile);
          cached = symbolAnswers.get(node);
        }
        if (!cached && isIdentifier(node) && isNativeSourceFile(sourceFile)) {
          resolveIdentifiersNamed(sourceFile, node.text);
          cached = symbolAnswers.get(node);
        }
        if (!cached) {
          cached = { answer: adaptSymbol(native.getSymbolAtLocation(node)) };
          symbolAnswers.set(node, cached);
        }
      }
      return cached.answer;
    },
    resolveName: (name, node, meaning, excludeGlobals) =>
      adaptSymbol(native.resolveName(name, meaning, node, excludeGlobals)),
    getBaseTypes: (type) => {
      const nativeType = nativeTypeOf(type);
      let cached = baseTypesCache.get(nativeType);
      if (!cached) {
        cached = nativeType.isClassOrInterface() ? native.getBaseTypes(nativeType).map(adaptType) : [];
        baseTypesCache.set(nativeType, cached);
      }
      return cached;
    },
    getNonNullableType: (type) => {
      const nativeType = nativeTypeOf(type);
      let cached = nonNullableTypes.get(nativeType);
      if (!cached) {
        cached = adaptType(native.getNonNullableType(nativeType));
        nonNullableTypes.set(nativeType, cached);
      }
      return cached;
    },
    getAwaitedType(type) {
      const nativeType = nativeTypeOf(type);
      const cached = awaitedTypes.get(nativeType);
      if (cached !== undefined) return cached ?? undefined;
      const awaited = native.getAwaitedType(nativeType);
      const adapted = awaited ? adaptType(awaited) : null;
      awaitedTypes.set(nativeType, adapted);
      return adapted ?? undefined;
    },
    isArrayType: (type) => {
      const nativeType = nativeTypeOf(type);
      let cached = arrayTypeFlags.get(nativeType);
      if (cached === undefined) {
        cached = native.isArrayType(nativeType);
        arrayTypeFlags.set(nativeType, cached);
      }
      return cached;
    },
    isTupleType: (type) => {
      const nativeType = nativeTypeOf(type);
      if (!(nativeType.objectFlags & ObjectFlags.Reference)) return false;
      return ((nativeType.getTarget()?.objectFlags ?? 0) & ObjectFlags.Tuple) !== 0;
    },
    getPropertyOfType(type, name) {
      const nativeType = nativeTypeOf(type);
      let properties = propertyLookups.get(nativeType);
      if (!properties) {
        properties = new Map();
        propertyLookups.set(nativeType, properties);
      }
      if (!properties.has(name)) properties.set(name, adaptSymbol(native.getPropertyOfType(nativeType, name)));
      return properties.get(name);
    },
    // TypeScript 6 names the value type `type`; the native API calls it `valueType`.
    getIndexInfosOfType: cachedLookup((type) =>
      native.getIndexInfosOfType(nativeTypeOf(type)).map((info) => ({
        keyType: adaptType(info.keyType),
        type: adaptType(info.valueType),
        isReadonly: info.isReadonly,
        declaration: info.declaration?.resolve(),
      })),
    ),
    // tsgo's handleGetTypeArguments assumes a TypeReference and panics on other types.
    getTypeArguments: (type) => {
      const nativeType = nativeTypeOf(type);
      let cached = typeArgumentsCache.get(nativeType);
      if (!cached) {
        cached =
          nativeType.objectFlags & ObjectFlags.Reference ? native.getTypeArguments(nativeType).map(adaptType) : [];
        typeArgumentsCache.set(nativeType, cached);
      }
      return cached;
    },
    getAliasedSymbol: (symbol) => {
      if (!isAdaptedSymbol(symbol)) throw new Error('Expected a symbol adapted by the native checker.');
      return symbol.resolveAlias();
    },
    getSymbolsAtLocations(nodes) {
      resolveSymbols(nodes);
      return nodes.map((node) => symbolAnswers.get(node)?.answer);
    },
    getShorthandAssignmentValueSymbol: (property) => property && shorthandValue(property),
    isTypeAssignableTo: (source, target) => native.isTypeAssignableTo(nativeTypeOf(source), nativeTypeOf(target)),
    typeToString: (type, enclosingDeclaration, flags) =>
      native.typeToString(nativeTypeOf(type), enclosingDeclaration, flags),
  };
  const shorthandValue = cachedLookup((property: Node) =>
    adaptSymbol(native.getShorthandAssignmentValueSymbol(property)),
  );
  return {
    getTypeChecker: () => checker,
    getCompilerOptions: () => options,
    getSourceFile: (fileName) => program.getSourceFile(fileName),
    getSourceFileNames: () => program.getSourceFileNames(),
    forEachSourceCandidate,
    getToolingSourceFiles() {
      toolingSources ??= program
        .getSourceFileNames()
        .filter((filename: string) => isSourceInput(filename) && !/[\\/]node_modules[\\/]/i.test(filename))
        .flatMap((filename: string) => program.getSourceFile(filename) ?? []);
      return toolingSources;
    },
  };
}

export { adaptProgram, forEachSourceCandidate };
