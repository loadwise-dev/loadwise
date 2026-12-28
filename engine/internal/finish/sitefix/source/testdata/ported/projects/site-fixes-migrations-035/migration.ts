export class M implements MigrationInterface {
  async up(queryRunner: QueryRunner): Promise<void> {
    await queryRunner.query("SET lock_timeout = '5s'");
    await (async () => {
      await queryRunner.query('RESET lock_timeout');
      await queryRunner.query('ALTER TABLE orders ADD COLUMN note text');
    })();
  }
}