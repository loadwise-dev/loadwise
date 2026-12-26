import { MigrationInterface, QueryRunner } from 'typeorm';

export class AddOrderIndex1700000000000 implements MigrationInterface {
  name = 'AddOrderIndex1700000000000';

  public async up(queryRunner: QueryRunner): Promise<void> {
    await queryRunner.query(`CREATE INDEX "orders_note_idx" ON "orders" ("note") WHERE "note" <> '\${draft}'`);
  }

  public async down(queryRunner: QueryRunner): Promise<void> {}
}
