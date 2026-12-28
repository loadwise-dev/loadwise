import { MigrationInterface, QueryRunner } from 'typeorm';

export class AddOrderIndex1700000000000 implements MigrationInterface {
  name = 'AddOrderIndex1700000000000';

  public async up(queryRunner: QueryRunner): Promise<void> {
    await queryRunner.query(`SET lock_timeout = '5s'; CREATE INDEX "orders_store_idx" ON "orders" ("store_id"); ALTER TABLE "orders" ADD COLUMN "x" int`);
  }

  public async down(queryRunner: QueryRunner): Promise<void> {}
}
