import ts from 'typescript';
import type {
  CompilerOptions,
  DocumentRegistry,
  DocumentRegistryBucketKey,
  IScriptSnapshot,
  JSDocParsingMode,
  ScriptKind,
  ScriptTarget,
  SourceFile,
} from 'typescript';

// Bound the number of distinct compiler-settings buckets kept alive in the shared document registry
// so large monorepos with many different tsconfig settings do not accumulate unbounded ASTs.
const maxLiveRegistryKeys = 2;

interface AcquiredDocument {
  filename: string;
  scriptKind: ScriptKind;
  impliedNodeFormat?: ReturnType<typeof ts.getImpliedNodeFormatForFile>;
  count: number;
}

interface SettingsBucket {
  settings: CompilerOptions;
  docs: Map<string, AcquiredDocument>;
  filenames: Set<string>;
}

interface SharedLibs {
  snapshots: Map<string, IScriptSnapshot>;
  acquire(
    filename: string,
    settings: CompilerOptions,
    snapshot: IScriptSnapshot,
    languageOptions: ScriptTarget | ts.CreateSourceFileOptions,
  ): SourceFile;
}

function createSharedLibs(docMode: JSDocParsingMode): SharedLibs {
  const registry: DocumentRegistry = ts.createDocumentRegistry(
    ts.sys.useCaseSensitiveFileNames,
    ts.sys.getCurrentDirectory(),
    docMode,
  );
  const snapshots = new Map<string, IScriptSnapshot>();
  const liveBuckets = new Map<DocumentRegistryBucketKey, SettingsBucket>();

  function evictOldestBucketIfNeeded(
    activeKey: DocumentRegistryBucketKey,
    settings: CompilerOptions,
    incomingFile: string,
  ): SettingsBucket {
    const existing = liveBuckets.get(activeKey);
    if (existing) {
      liveBuckets.delete(activeKey);
      liveBuckets.set(activeKey, existing);
      return existing;
    }
    while (liveBuckets.size >= maxLiveRegistryKeys) {
      const oldest = liveBuckets.entries().next().value;
      if (!oldest) break;
      const [oldestKey, bucket] = oldest;
      liveBuckets.delete(oldestKey);
      for (const meta of bucket.docs.values()) {
        for (let i = 0; i < meta.count; i++) {
          registry.releaseDocument(meta.filename, bucket.settings, meta.scriptKind, meta.impliedNodeFormat);
        }
      }
      const remaining = [...liveBuckets.values()];
      for (const filename of bucket.filenames) {
        if (filename !== incomingFile && !remaining.some((other) => other.filenames.has(filename))) {
          snapshots.delete(filename);
        }
      }
    }
    const fresh: SettingsBucket = { settings, docs: new Map(), filenames: new Set() };
    liveBuckets.set(activeKey, fresh);
    return fresh;
  }

  return {
    snapshots,
    acquire(filename, settings, snapshot, languageOptions) {
      const key = registry.getKeyForCompilationSettings(settings);
      const bucket = evictOldestBucketIfNeeded(key, settings, filename);
      const impliedNodeFormat = typeof languageOptions === 'object' ? languageOptions.impliedNodeFormat : undefined;
      const scriptKind = ts.ScriptKind.TS;
      const source = registry.acquireDocument(filename, settings, snapshot, ts.version, scriptKind, languageOptions);
      const documentKey = `${filename}\0${scriptKind}\0${impliedNodeFormat ?? ''}`;
      const prior = bucket.docs.get(documentKey);
      if (prior) prior.count++;
      else {
        bucket.docs.set(documentKey, { filename, scriptKind, impliedNodeFormat, count: 1 });
        bucket.filenames.add(filename);
      }
      return source;
    },
  };
}

export { createSharedLibs };
export type { SharedLibs };
