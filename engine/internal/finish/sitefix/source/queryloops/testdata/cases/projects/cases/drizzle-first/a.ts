import { eq } from 'drizzle-orm';
export async function run(items: Item[]) {
  for (const item of items) {
    const row = await db.query.users.findFirst({ where: eq(users.email, item.email), with: { team: true } });
    use(row);
  }
}
