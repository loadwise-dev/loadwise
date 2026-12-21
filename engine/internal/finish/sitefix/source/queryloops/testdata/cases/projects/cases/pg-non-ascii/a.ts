export async function run() {
  const label = 'é😀'; const total = (await pool.query('SELECT id, naïve FROM café WHERE x = 1')).rows.length;
  return total + label;
}
