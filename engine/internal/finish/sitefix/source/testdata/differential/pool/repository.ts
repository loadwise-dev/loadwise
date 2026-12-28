import { Pool } from 'pg';

export class Repository {
	private pool = new Pool();
	private client = 1;

	async save(name: string) {
		await this.pool.query('BEGIN');
		await this.pool['query']("INSERT INTO t (name) VALUES ($1)", [name]);
		await this.pool.query({ text: 'COMMIT' });
	}

	async report() {
		await this.pool.query('BEGIN');
		const rows = await this.pool.query(`
			SELECT *
			FROM t`);
		console.log(rows);
		await this.pool.query('COMMIT');
	}
}
