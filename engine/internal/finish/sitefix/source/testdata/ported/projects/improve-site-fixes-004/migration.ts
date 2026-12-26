import { MigrationInterface, QueryRunner } from 'typeorm';

export class AddOrderIndex1700000000000 implements MigrationInterface {
  name = 'AddOrderIndex1700000000000';

  public async up(queryRunner: QueryRunner): Promise<void> {
    await queryRunner.query(`ALTER TABLE "orders" ADD COLUMN "x" int; CREATE INDEX "orders_store_idx" ON "orders" ("store_id")`);
  }

  public async down(queryRunner: QueryRunner): Promise<void> {}
}
