import type { CheckerResult, ScanOptions as DeclaredOptions, ScanResult as DeclaredResult } from '../../types/scan.js';
import type { PackageScope, ScanResult as SourceResult } from '../../lib/shared/types.js';
import type { scan as scanImplementation } from '../../lib/shared/node-scan.js';
import type { scan as declaredScan } from '../../types/scan.js';

// The hand-written public declaration and the implementation must accept and return each other's types.
type Mutual<Left, Right extends Left, _Reverse extends Right = Left & Right> = Right;
export type ScanApiChecks = [
  Mutual<Parameters<typeof declaredScan>, Parameters<typeof scanImplementation>>,
  Mutual<Parameters<typeof scanImplementation>, Parameters<typeof declaredScan>>,
  Mutual<ReturnType<typeof declaredScan>, ReturnType<typeof scanImplementation>>,
  Mutual<ReturnType<typeof scanImplementation>, ReturnType<typeof declaredScan>>,
  Mutual<DeclaredOptions | undefined, NonNullable<Parameters<typeof scanImplementation>[0]> | undefined>,
  Mutual<DeclaredResult, Awaited<ReturnType<typeof scanImplementation>>>,
  // A missing optional field otherwise falls through the public report's unknown index signature.
  Mutual<readonly PackageScope[] | undefined, CheckerResult['packages']>,
  Mutual<CheckerResult['packages'], SourceResult['packages']>,
];
