import { MigrationInterface, QueryRunner } from 'typeorm';

export class AddOrderIndex1700000000000 implements MigrationInterface {
  name = 'AddOrderIndex1700000000000';

  public async up(queryRunner: QueryRunner): Promise<void> {
    await queryRunner.query(`CREATE INDEX "orders_store_idx" ON "orders" ("store_id"); COMMENT ON INDEX "orders_store_idx" IS 'by store'`);
  }

  public async down(queryRunner: QueryRunner): Promise<void> {}
}
