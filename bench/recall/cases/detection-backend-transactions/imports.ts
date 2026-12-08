// Row imports. Positives open one transaction per row or call out mid-transaction; negatives do not.
import got from 'got';
import { knex as connect } from 'knex';
import { Pool } from 'mysql2/promise';

const knex = connect({});
const pool = new Pool();

export class RowImporter {
  async importRows(rows: object[], pages: object[][]) {
    for (const row of rows) await this.saveRow(row); // expect: orm-transaction-in-loop
    for (const page of pages) await this.savePage(page); // clean: orm-transaction-in-loop
  }

  async settle(orderId: number) {
    const conn = await pool.getConnection();
    await conn.beginTransaction();
    await conn.execute('UPDATE orders SET settled = 1 WHERE id = ?', [orderId]);
    await got.post('https://ledger.example/settle'); // expect: external-call-in-transaction
    await conn.commit();
    await got.post('https://ledger.example/notify'); // clean: external-call-in-transaction
    conn.release();
  }

  private async saveRow(row: object) {
    await knex.transaction(async (trx) => trx('rows').insert(row));
  }

  private async savePage(page: object[]) {
    await knex.transaction(async (trx) => trx('rows').insert(page));
  }
}
