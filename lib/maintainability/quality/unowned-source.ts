import { generatedSource } from './duplicates.js';
import { isVendoredMinified } from '../../shared/analysis/execution-context.js';
import { isVendoredOrSamplePath } from '../analysis/source-exclusions.js';
import type { SourceFile } from 'typescript';

// Code generators (GraphQL codegen, Prisma, OpenAPI clients) write casts and directives the team cannot edit.
const GENERATED_PATH = /(?:(?:^|\/)(?:__generated__|generated[\w-]*|gen)\/)|(?:\.(?:generated|gen)\.[cm]?[jt]sx?$)/i;

// Declaration files, generated, vendored and sample code that the type-safety rules leave to their owners.
function isExcludedSource(file: string, sourceFile: SourceFile): boolean {
  const normalized = file.replaceAll('\\', '/');
  return (
    isVendoredOrSamplePath(normalized) ||
    GENERATED_PATH.test(normalized) ||
    /\.d\.[cm]?ts$/i.test(normalized) ||
    isVendoredMinified(file) ||
    Boolean(generatedSource(sourceFile, file))
  );
}

export { isExcludedSource };
