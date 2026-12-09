// SEO rules for frontend projects: the route head (title, description, robots) and server-rendered
// content. Each runs once per file; frontend-navigation-without-link runs per JSX element from the
// frontend node walk.
import type { PerformanceRuleContext } from '../../../shared/types.js';
import type { SourceFile } from 'typescript';
import { checkAngularRouteTitles } from './angular-routes.js';
import { checkClientFetchedContent } from './client-fetched-content.js';
import { clearManifestDependenciesCache } from './component-pages.js';
import { clearPackageRootCache } from './next-routes.js';
import { checkNuxtFetchWaterfall } from './nuxt-fetch-waterfall.js';
import { checkNuxtPage } from './nuxt-routes.js';
import { checkNuxtSitewideNoindex } from './nuxt-sitewide-noindex.js';
import { checkRouteMetadata } from './route-metadata.js';
import { checkSitewideNoindex } from './sitewide-noindex.js';
import { checkSvelteLoadWaterfall } from './sveltekit-load.js';
import { checkSvelteKitPage } from './sveltekit-routes.js';

// The package caches live for one scan: a new program is a new scan, and the caches' own queued cleanup empties them
// after its synchronous pass. Keeping them for the scan means every file reuses the package roots and manifests read
// for the first one, while a later scan never sees the previous scan's metadata. The marker is dropped in the same
// queued pass so a scan does not keep its program alive.
let cacheProgram: unknown;

function checkSeoFile(sourceFile: SourceFile, context: PerformanceRuleContext): void {
  if (cacheProgram !== context.program) {
    cacheProgram = context.program;
    clearPackageRootCache();
    clearManifestDependenciesCache();
    queueMicrotask(() => {
      cacheProgram = undefined;
    });
  }
  checkRouteMetadata(sourceFile, context);
  checkSitewideNoindex(sourceFile, context);
  checkClientFetchedContent(sourceFile, context);
  // The Nuxt, SvelteKit and Angular equivalents.
  checkNuxtPage(sourceFile, context);
  checkNuxtFetchWaterfall(sourceFile, context);
  checkNuxtSitewideNoindex(sourceFile, context);
  checkSvelteKitPage(sourceFile, context);
  checkSvelteLoadWaterfall(sourceFile, context);
  checkAngularRouteTitles(sourceFile, context);
}

export { checkSeoFile };
