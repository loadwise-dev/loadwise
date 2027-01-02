package queryloopsguard

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestSerialTransactionalSelectorRead(t *testing.T) {
	const source = `
import { InferEntityType, IMedusaInternalService } from '@medusajs/framework/types';
import { InjectTransactionManager, ModulesSdkUtils } from '@medusajs/framework/utils';
declare const Product: any;
class Service extends ModulesSdkUtils.MedusaService({ Product }) {
  protected readonly products: IMedusaInternalService<InferEntityType<typeof Product>>;
  constructor({ products }: any) { super(); this.products = products; }
  @InjectTransactionManager() async read(rows: any[], shared: any, fixed: any) {
    for (const { filter, data } of rows) {
      const matches = await this.products.list({ ...filter }, {}, shared);
      use(matches, data);
    }
    for (const { filter } of rows) {
      const matches = await this.products.list({ ...fixed });
    }
    for (const { filter } of rows) {
      const matches = await this.products.list({ ...filter, id: 1 });
    }
    for (const { filter } of rows) {
      const matches = await this.products.list({ ...filter }, { cache: true });
    }
    for (const { filter } of rows) {
      reset(filter);
      const matches = await this.products.list({ ...filter });
    }
    for (const { filter = fixed } of rows) {
      const matches = await this.products.list({ ...filter });
    }
    for (const { filter } of rows) {
      const pending = this.products.list({ ...filter });
    }
  }
  async plain(rows: any[]) {
    for (const { filter } of rows) {
      const matches = await this.products.list({ ...filter });
    }
  }
}`
	project := testprogram.New(t, map[string]string{"service.ts": source})
	assertSerialRowRead(t, project, "service.ts", "this.products.list({ ...filter }, {}, shared)")
}
