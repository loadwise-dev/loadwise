import path from 'node:path';
import { createPositionIndex } from '../sql/locations.js';
import type { ContractFinding, ContractSide } from '../types/contract-findings.js';

type Token = { value: string; offset: number };
type Field = { type: string; offset: number; entry?: { key: string; value: string } };
type Message = { name: string; fields: Map<number, Field> };
type Rpc = { name: string; offset: number };
type ProtoImport = { filename: string; required: boolean };
type Module = { imports: ProtoImport[]; messages: Message[]; enums: string[]; operations: Rpc[] };
type Snapshot = {
  root: Module;
  messages: Set<string>;
  enums: Set<string>;
  unavailable: Set<string>;
  missing: Set<string>;
};
type ReadProto = (side: ContractSide, file: string) => string | null;
type HasProto = (side: ContractSide, file: string) => boolean;
type BlockKind = 'file' | 'message' | 'service' | 'unknown';
type ProtoComparisonOptions = { movedRpcs?: ReadonlySet<string>; exists?: HasProto };

const wellKnownProtos = new Map<string, { messages: readonly string[]; enums: readonly string[] }>([
  ['google/protobuf/timestamp.proto', { messages: ['google.protobuf.Timestamp'], enums: [] }],
  ['google/protobuf/duration.proto', { messages: ['google.protobuf.Duration'], enums: [] }],
  ['google/protobuf/any.proto', { messages: ['google.protobuf.Any'], enums: [] }],
  ['google/protobuf/empty.proto', { messages: ['google.protobuf.Empty'], enums: [] }],
  [
    'google/protobuf/struct.proto',
    {
      messages: ['google.protobuf.Struct', 'google.protobuf.Value', 'google.protobuf.ListValue'],
      enums: ['google.protobuf.NullValue'],
    },
  ],
  ['google/protobuf/field_mask.proto', { messages: ['google.protobuf.FieldMask'], enums: [] }],
  [
    'google/protobuf/wrappers.proto',
    {
      messages: [
        'google.protobuf.DoubleValue',
        'google.protobuf.FloatValue',
        'google.protobuf.Int64Value',
        'google.protobuf.UInt64Value',
        'google.protobuf.Int32Value',
        'google.protobuf.UInt32Value',
        'google.protobuf.BoolValue',
        'google.protobuf.StringValue',
        'google.protobuf.BytesValue',
      ],
      enums: [],
    },
  ],
]);

const identifier = /^[a-z_][a-z0-9_]*$/i;
const rpcType = String.raw`(?:stream )?(?:\. )?[a-zA-Z_]\w*(?: \. [a-zA-Z_]\w*)*`;
const rpcPattern = new RegExp(String.raw`^rpc [a-zA-Z_]\w* \( ${rpcType} \) returns \( ${rpcType} \)$`);
const tokens = /\/\*[\s\S]*?\*\/|\/\/[^\r\n]*|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[a-z_][a-z0-9_]*|\d+|[^\s]/gi;
const fieldPattern = /^(\.?[a-z_]\w*(?:\.[a-z_]\w*)*) ([a-z_]\w*) = (\d+)$/i;
const mapFieldPattern =
  /^map < (\.?[a-z_]\w*(?:\.[a-z_]\w*)*) , ?(\.?[a-z_]\w*(?:\.[a-z_]\w*)*) > ([a-z_]\w*) = (\d+)$/i;
// Repeated fields carry each element with the element's own wire type, so the label does not change
// what is compared.
const fieldLabels = new Set(['optional', 'required', 'repeated']);
const scalarWireType = new Map([
  ['double', '64-bit'],
  ['fixed64', '64-bit'],
  ['sfixed64', '64-bit'],
  ['float', '32-bit'],
  ['fixed32', '32-bit'],
  ['sfixed32', '32-bit'],
  ['int32', 'varint'],
  ['int64', 'varint'],
  ['uint32', 'varint'],
  ['uint64', 'varint'],
  ['sint32', 'varint'],
  ['sint64', 'varint'],
  ['bool', 'varint'],
  ['string', 'length-delimited'],
  ['bytes', 'length-delimited'],
]);

function serviceMember(statement: readonly Token[], prefix: string, operations: Rpc[]) {
  if (!statement.length || statement[0].value === 'option') return;
  const header = statement.map(({ value }) => value).join(' ');
  if (!rpcPattern.test(header)) throw new Error('Invalid Protobuf service member.');
  operations.push({ name: prefix + '.' + statement[1].value, offset: statement[0].offset });
}

function messageField(statement: readonly Token[], message: Message): void {
  if (!statement.length) return;
  const keyword = statement[0].value;
  const options = statement.findIndex(({ value }) => value === '[');
  const start = fieldLabels.has(keyword) ? 1 : 0;
  const parts = statement.slice(start, options < 0 ? undefined : options);
  const text = parts
    .map(({ value }) => value)
    .join(' ')
    .replaceAll(/ ?\. ?/g, '.');
  const offset = statement[0].offset;
  const field = fieldPattern.exec(text);
  if (field) {
    message.fields.set(Number(field[3]), { type: field[1], offset });
    return;
  }
  const mapField = mapFieldPattern.exec(text);
  if (mapField) {
    const [, key, value, , number] = mapField;
    message.fields.set(Number(number), { type: `map<${key}, ${value}>`, offset, entry: { key, value } });
  }
}

function protobufModule(text: string): Module {
  const source: Token[] = [...text.matchAll(tokens)]
    .filter(([value]) => !value.startsWith('//') && !value.startsWith('/*'))
    .map((match) => ({ value: match[0], offset: match.index }));
  const imports: ProtoImport[] = [];
  const messages: Message[] = [];
  const enums: string[] = [];
  const operations: Rpc[] = [];
  let packageName = '';
  let cursor = 0;
  function openDeclaration(kind: BlockKind, prefix: string, statement: readonly Token[], message?: Message) {
    const [keyword, name] = statement.map(({ value }) => value);
    if (kind === 'file' && !['message', 'enum', 'service', 'extend', 'option'].includes(keyword))
      throw new Error('Unknown top-level Protobuf declaration.');
    const fullName = prefix ? prefix + '.' + name : packageName ? packageName + '.' + name : name;
    if (name && identifier.test(name) && declaredBlock(kind, keyword, fullName)) return;
    if (kind === 'service') serviceMember(statement, prefix, operations);
    block(
      kind === 'message' && keyword === 'oneof' ? 'message' : 'unknown',
      prefix,
      keyword === 'oneof' ? message : undefined,
    );
  }
  function declaredBlock(kind: BlockKind, keyword: string, fullName: string): boolean {
    if (kind === 'file' && keyword === 'service') {
      block('service', fullName);
      return true;
    }
    if (kind !== 'file' && kind !== 'message') return false;
    if (keyword === 'message') {
      const child = { name: fullName, fields: new Map<number, Field>() };
      messages.push(child);
      block('message', fullName, child);
      return true;
    }
    if (keyword === 'enum') {
      enums.push(fullName);
      block('unknown', fullName);
      return true;
    }
    return false;
  }
  function fileStatement(statement: readonly Token[], keyword?: string, modifier?: string) {
    if (keyword && !['syntax', 'edition', 'package', 'import', 'option'].includes(keyword))
      throw new Error('Unknown top-level Protobuf statement.');
    if (keyword === 'package')
      packageName = statement
        .slice(1)
        .map(({ value }) => value)
        .join('');
    if (keyword !== 'import') return;
    const filename = statement.at(-1)?.value;
    if (!filename || !/^["'][\w./-]+["']$/.test(filename)) throw new Error('Invalid import in Protobuf source.');
    imports.push({ filename: filename.slice(1, -1), required: modifier !== 'weak' });
  }
  function finishStatement(kind: BlockKind, prefix: string, statement: readonly Token[], message?: Message) {
    if (kind === 'file') fileStatement(statement, statement[0]?.value, statement[1]?.value);
    if (kind === 'service') serviceMember(statement, prefix, operations);
    if (message) messageField(statement, message);
  }
  function block(kind: BlockKind, prefix: string, message?: Message) {
    let statement: Token[] = [];
    while (cursor < source.length) {
      const token = source[cursor++];
      if (token.value === '}') {
        if (kind === 'file') throw new Error('Unexpected closing brace in Protobuf source.');
        if (kind !== 'unknown' && statement.length) throw new Error('Incomplete statement in Protobuf source.');
        return;
      }
      if (token.value === '{') openDeclaration(kind, prefix, statement, message);
      else if (token.value === ';') finishStatement(kind, prefix, statement, message);
      else {
        statement.push(token);
        continue;
      }
      statement = [];
    }
    if (kind !== 'file') throw new Error('Unclosed block in Protobuf source.');
    if (statement.length) throw new Error('Incomplete statement in Protobuf source.');
  }
  block('file', '');
  return { imports, messages, enums, operations };
}

function snapshot(side: ContractSide, file: string, text: string, read: ReadProto, exists?: HasProto): Snapshot {
  const root = protobufModule(text);
  const messages = new Set(root.messages.map(({ name }) => name));
  const enums = new Set(root.enums);
  const unavailable = new Set<string>();
  const missing = new Set<string>();
  const seen = new Set([file]);
  function visitImported(candidate: string, imported: string | null): void {
    if (imported === null) {
      // A failed read of a preferred file must not substitute a differently scoped declaration.
      unavailable.add(candidate);
      return;
    }
    seen.add(candidate);
    try {
      const child = protobufModule(imported);
      child.messages.forEach(({ name }) => messages.add(name));
      child.enums.forEach((name) => enums.add(name));
      visit(candidate, child);
    } catch {
      unavailable.add(candidate);
    }
  }
  function resolveImport(from: string, filename: string): boolean {
    const candidates = [
      ...new Set([path.posix.normalize(path.posix.join(path.posix.dirname(from), filename)), filename]),
    ];
    for (const candidate of candidates) {
      if (path.posix.isAbsolute(candidate) || candidate === '..' || candidate.startsWith('../')) continue;
      if (seen.has(candidate)) return true;
      const imported = read(side, candidate);
      if (imported === null && !exists?.(side, candidate)) continue;
      visitImported(candidate, imported);
      return true;
    }
    return false;
  }
  function visit(from: string, module: Module): void {
    for (const { filename, required } of module.imports) {
      if (resolveImport(from, filename) || !required) continue;
      const wellKnown = wellKnownProtos.get(filename);
      if (wellKnown) {
        wellKnown.messages.forEach((name) => messages.add(name));
        wellKnown.enums.forEach((name) => enums.add(name));
      } else {
        missing.add(filename);
      }
    }
  }
  visit(file, root);
  return { root, messages, enums, unavailable, missing };
}

function wireType(snapshot: Snapshot, scope: string, type: string): string | undefined {
  const scalar = scalarWireType.get(type);
  if (scalar) return scalar;
  const prefixes = scope.split('.');
  const names = [type.replace(/^\./, '')];
  if (!type.startsWith('.')) {
    for (let depth = 1; depth <= prefixes.length; depth++)
      names.unshift(prefixes.slice(0, depth).join('.') + '.' + type);
  }
  for (const name of names) {
    if (snapshot.messages.has(name)) return 'length-delimited';
    if (snapshot.enums.has(name)) return 'varint';
  }
}

// A map is a repeated entry message, so against another map its key and value types are compared and
// against anything else it is a length-delimited message.
function fieldWireType(snapshot: Snapshot, scope: string, field: Field, compareEntries: boolean) {
  if (!field.entry) return wireType(snapshot, scope, field.type);
  if (!compareEntries) return 'length-delimited';
  const key = wireType(snapshot, scope, field.entry.key);
  const value = wireType(snapshot, scope, field.entry.value);
  return key && value ? `map<${key}, ${value}>` : undefined;
}

export function protobufRpcNames(text: string): string[] {
  return protobufModule(text).operations.map(({ name }) => name);
}

export function compareProtobuf(
  oldText: string,
  newText: string,
  file: string,
  read: ReadProto,
  { movedRpcs, exists }: ProtoComparisonOptions = {},
) {
  const before = snapshot('old', file, oldText, read, exists);
  const after = snapshot('new', file, newText, read, exists);
  const nextMessages = new Map(after.root.messages.map((message) => [message.name, message]));
  const nextRpcs = new Set(after.root.operations.map(({ name }) => name));
  const oldLocations = createPositionIndex(oldText);
  const newLocations = createPositionIndex(newText);
  const findings: ContractFinding[] = [];
  for (const rpc of before.root.operations) {
    if (nextRpcs.has(rpc.name) || movedRpcs?.has(rpc.name)) continue;
    findings.push({
      ...oldLocations.fromCharOffset(rpc.offset),
      ruleId: 'api-removed-operation',
      side: 'old',
      message: `Protobuf RPC ${rpc.name} was removed.`,
    });
  }
  let hasUnresolvedTypeChange = false;
  for (const { name, fields } of before.root.messages) {
    const next = nextMessages.get(name);
    if (!next) continue;
    for (const [number, field] of fields) {
      const replacement = next.fields.get(number);
      if (!replacement) continue;
      const compareEntries = field.entry !== undefined && replacement.entry !== undefined;
      const oldType = fieldWireType(before, name, field, compareEntries);
      const newType = fieldWireType(after, name, replacement, compareEntries);
      if (!oldType || !newType) {
        hasUnresolvedTypeChange ||= field.type !== replacement.type;
        continue;
      }
      if (oldType === newType) continue;
      findings.push({
        ...newLocations.fromCharOffset(replacement.offset),
        ruleId: 'api-type-changed',
        side: 'new',
        message: `Protobuf field ${name} #${number} changed from ${field.type} (${oldType}) to ${replacement.type} (${newType}).`,
      });
    }
  }
  const missingOnOneSide = [
    ...[...before.missing].filter((missingFile) => !after.missing.has(missingFile)),
    ...[...after.missing].filter((missingFile) => !before.missing.has(missingFile)),
  ];
  const missingOnBothSides = hasUnresolvedTypeChange
    ? [...before.missing].filter((missingFile) => after.missing.has(missingFile))
    : [];
  const unavailable = [
    ...new Set([...before.unavailable, ...after.unavailable, ...missingOnOneSide, ...missingOnBothSides]),
  ];
  return { findings, unavailable };
}
