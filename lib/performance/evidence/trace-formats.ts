import type { OtlpRecord } from '../types/otlp-trace.js';
import { isRecord } from '../../shared/system/is-record.js';

type LegacyFormat = 'Jaeger' | 'Zipkin';

interface Tag {
  key: string;
  value: OtlpRecord;
}

interface LegacyBatch {
  resource: { attributes: Tag[] };
  scopeSpans: { spans: OtlpRecord[] }[];
}

const spanKinds: Readonly<Record<string, number>> = { internal: 1, server: 2, client: 3, producer: 4, consumer: 5 };
const nanosecondsPerMicrosecond = 1_000n;

function records(value: unknown, field: string): OtlpRecord[] {
  if (!Array.isArray(value) || !value.every(isRecord)) throw new TypeError(`Invalid ${field} array.`);
  return value;
}

function microseconds(value: unknown, field: string): bigint | undefined {
  if (value === undefined) return undefined;
  if (typeof value === 'number' && Number.isSafeInteger(value) && value >= 0) return BigInt(value);
  if (typeof value === 'string' && /^\d{1,20}$/.test(value)) return BigInt(value);
  throw new TypeError(`Invalid ${field} microsecond value.`);
}

function timing(start: bigint | undefined, duration: bigint | undefined): OtlpRecord {
  if (start === undefined || duration === undefined) return {};
  return {
    startTimeUnixNano: String(start * nanosecondsPerMicrosecond),
    endTimeUnixNano: String((start + duration) * nanosecondsPerMicrosecond),
  };
}

function traceId(value: unknown, format: LegacyFormat): string {
  if (typeof value !== 'string' || !/^(?:[a-f\d]{16}|[a-f\d]{32})$/i.test(value) || /^0+$/.test(value)) {
    throw new TypeError(`Invalid ${format} trace ID.`);
  }
  return value.toLowerCase().padStart(32, '0');
}

function spanId(value: unknown, format: LegacyFormat): string {
  if (typeof value !== 'string' || !/^[a-f\d]{16}$/i.test(value) || /^0+$/.test(value)) {
    throw new TypeError(`Invalid ${format} span ID.`);
  }
  return value.toLowerCase();
}

function kind(value: unknown, format: LegacyFormat): number | undefined {
  if (value === undefined) return undefined;
  if (typeof value === 'string' && Object.hasOwn(spanKinds, value.toLowerCase())) {
    return spanKinds[value.toLowerCase()];
  }
  throw new TypeError(`Invalid ${format} span kind.`);
}

function service(value: unknown, format: LegacyFormat): Tag[] {
  if (value === undefined || value === '') return [];
  if (typeof value !== 'string') throw new TypeError(`Invalid ${format} service name.`);
  return [{ key: 'service.name', value: { stringValue: value } }];
}

function jaegerTags(value: unknown): Tag[] {
  return records(value ?? [], 'Jaeger tags').map(({ key, type, value: tag }) => {
    if (typeof key !== 'string' || !key) throw new TypeError('Invalid Jaeger tag key.');
    if (type === 'string' && typeof tag === 'string') return { key, value: { stringValue: tag } };
    if (type === 'bool' && typeof tag === 'boolean') return { key, value: { boolValue: tag } };
    if (type === 'int64' && (Number.isSafeInteger(tag) || (typeof tag === 'string' && /^-?\d+$/.test(tag)))) {
      return { key, value: { intValue: tag } };
    }
    if (type === 'float64' && typeof tag === 'number' && Number.isFinite(tag)) {
      return { key, value: { doubleValue: tag } };
    }
    if (type === 'binary' && typeof tag === 'string') return { key, value: { bytesValue: tag } };
    throw new TypeError('Invalid Jaeger tag value.');
  });
}

function zipkinTags(value: unknown): Tag[] {
  if (value === undefined || value === null) return [];
  if (!isRecord(value)) throw new TypeError('Invalid Zipkin tags object.');
  return Object.entries(value).map(([key, tag]) => {
    if (!key || typeof tag !== 'string') throw new TypeError('Invalid Zipkin tag value.');
    if (key === 'db.redis.database_index' && /^\d+$/.test(tag)) {
      const databaseIndex = Number(tag);
      if (Number.isSafeInteger(databaseIndex)) return { key, value: { intValue: databaseIndex } };
    }
    return { key, value: { stringValue: tag } };
  });
}

function jaegerParent(value: unknown, trace: string): string | undefined {
  for (const reference of records(value ?? [], 'Jaeger references')) {
    if (reference.refType !== 'CHILD_OF' || traceId(reference.traceID, 'Jaeger') !== trace) continue;
    return spanId(reference.spanID, 'Jaeger');
  }
}

function legacyStatus(attributes: readonly Tag[], failed: boolean): { code: number } | undefined {
  const statusCode = attributes.find(({ key }) => key === 'otel.status_code')?.value.stringValue;
  return failed || statusCode === 'ERROR' ? { code: 2 } : statusCode === 'OK' ? { code: 1 } : undefined;
}

function jaegerResourceTags(processes: unknown, processId: unknown): Tag[] {
  const process =
    isRecord(processes) && typeof processId === 'string' && Object.hasOwn(processes, processId)
      ? processes[processId]
      : undefined;
  if (process !== undefined && !isRecord(process)) throw new TypeError('Invalid Jaeger process.');
  const tags = service(process?.serviceName, 'Jaeger');
  tags.push(...jaegerTags(process?.tags).filter(({ key }) => key !== 'service.name'));
  return tags;
}

function* jaegerBatches(traces: OtlpRecord[]): Generator<LegacyBatch> {
  for (const trace of traces) {
    const normalizedTraceId = traceId(trace.traceID, 'Jaeger');
    if (trace.processes !== undefined && !isRecord(trace.processes)) throw new TypeError('Invalid Jaeger processes.');
    const groups = new Map<unknown, LegacyBatch>();
    for (const span of records(trace.spans, 'Jaeger spans')) {
      const clock = timing(
        microseconds(span.startTime, 'Jaeger startTime'),
        microseconds(span.duration, 'Jaeger duration'),
      );
      if (span.traceID !== undefined && traceId(span.traceID, 'Jaeger') !== normalizedTraceId) {
        throw new TypeError('Jaeger span trace ID does not match its containing trace.');
      }
      const attributes = jaegerTags(span.tags);
      let group = groups.get(span.processID);
      if (!group) {
        group = {
          resource: { attributes: jaegerResourceTags(trace.processes, span.processID) },
          scopeSpans: [{ spans: [] }],
        };
        groups.set(span.processID, group);
      }
      group.scopeSpans[0].spans.push({
        traceId: normalizedTraceId,
        spanId: spanId(span.spanID, 'Jaeger'),
        parentSpanId: jaegerParent(span.references, normalizedTraceId),
        name: span.operationName,
        kind: kind(attributes.find(({ key }) => key === 'span.kind')?.value.stringValue, 'Jaeger'),
        status: legacyStatus(
          attributes,
          attributes.some(({ key, value }) => key === 'error' && value.boolValue === true),
        ),
        attributes: attributes.filter(({ key }) => key !== 'otel.status_code'),
        ...clock,
      });
    }
    yield* groups.values();
  }
}

function* zipkinBatches(document: unknown[]): Generator<LegacyBatch> {
  const batches = document.every(Array.isArray) ? document : [document];
  for (const input of batches) {
    const groups = new Map<unknown, LegacyBatch>();
    for (const span of records(input, 'Zipkin spans')) {
      if (span.localEndpoint !== undefined && span.localEndpoint !== null && !isRecord(span.localEndpoint)) {
        throw new TypeError('Invalid Zipkin local endpoint.');
      }
      const serviceName = span.localEndpoint?.serviceName;
      let group = groups.get(serviceName);
      if (!group) {
        group = { resource: { attributes: service(serviceName, 'Zipkin') }, scopeSpans: [{ spans: [] }] };
        groups.set(serviceName, group);
      }
      const attributes = zipkinTags(span.tags);
      const error = attributes.find(({ key }) => key === 'error')?.value.stringValue;
      group.scopeSpans[0].spans.push({
        traceId: traceId(span.traceId, 'Zipkin'),
        spanId: spanId(span.id, 'Zipkin'),
        parentSpanId:
          span.parentId === undefined || span.parentId === null ? undefined : spanId(span.parentId, 'Zipkin'),
        name: span.name,
        kind: kind(span.kind, 'Zipkin'),
        status: legacyStatus(attributes, error !== undefined && error !== 'false'),
        attributes: attributes.filter(({ key }) => key !== 'otel.status_code' && key !== 'error'),
        ...timing(microseconds(span.timestamp, 'Zipkin timestamp'), microseconds(span.duration, 'Zipkin duration')),
      });
    }
    yield* groups.values();
  }
}

export function legacyTraceBatches(document: unknown): Iterable<LegacyBatch> | undefined {
  if (Array.isArray(document)) return zipkinBatches(document);
  if (!isRecord(document) || Object.hasOwn(document, 'resourceSpans')) return undefined;
  if (Object.hasOwn(document, 'data')) return jaegerBatches(records(document.data, 'Jaeger data'));
  if (Object.hasOwn(document, 'traceID')) return jaegerBatches([document]);
}
