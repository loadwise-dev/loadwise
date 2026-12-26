import { Migration } from '@mikro-orm/migrations';
export class Migration20240101 extends Migration {
  async up(): Promise<void> {
    this.addSql('CREATE INDEX orders_store_idx ON orders (store_id);');
  }
}
