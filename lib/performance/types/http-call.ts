// How an outgoing HTTP call is written: which library it uses and where its options and limits
// live.
import type { Identifier } from 'typescript';

type HttpLibrary = 'fetch' | 'axios' | 'got' | 'undici' | 'node-fetch' | 'superagent' | 'http';

export interface HttpCallDescription {
  library: HttpLibrary;
  /** The imported or global identifier the call goes through (`fetch`, `axios`, `got`…). */
  receiver: Identifier;
  /** Which argument holds the options object; -1 when the limit is chained or set on the request. */
  optionsIndex: number;
  /** Option keys that put a limit on the call. */
  limitKeys: readonly string[];
  /** The option a fix adds to give the call a limit. */
  limitProperty: string;
}
