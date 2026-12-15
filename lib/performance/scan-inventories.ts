import { withManifestInventory } from '../reliability/manifest-snapshot.js';
import { withNextEnvInventory } from '../shared/analysis/next-env-config.js';
import { withSiblingConfigInventory } from '../shared/analysis/sibling-configs.js';
import { withSeoPackageInventory } from './frontend/seo/package-inventory.js';
import { withSchemaInventory } from './schema/context.js';
import { withPrismaPackageInventory } from './schema/prisma-owners.js';
import { withReviewPaths } from './analysis/review-context.js';

function withSourceScanInventories<Result>(scan: () => Result): Result {
  return withManifestInventory(() =>
    withNextEnvInventory(() =>
      withSchemaInventory(() =>
        withPrismaPackageInventory(() =>
          withSeoPackageInventory(() => withSiblingConfigInventory(() => withReviewPaths(scan))),
        ),
      ),
    ),
  );
}

export { withSourceScanInventories };
