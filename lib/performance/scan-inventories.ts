import { withManifestInventory } from '../reliability/manifest-snapshot.js';
import { withNextEnvInventory } from '../shared/analysis/next-env-config.js';
import { withSiblingConfigInventory } from '../shared/analysis/sibling-configs.js';
import { withSeoPackageInventory } from './frontend/seo/package-inventory.js';
import { withPrismaPackageInventory } from './schema/prisma-owners.js';

function withSourceScanInventories<Result>(scan: () => Result): Result {
  return withManifestInventory(() =>
    withNextEnvInventory(() =>
      withPrismaPackageInventory(() => withSeoPackageInventory(() => withSiblingConfigInventory(scan))),
    ),
  );
}

export { withSourceScanInventories };
