import { eq } from 'drizzle-orm';
export async function run(items: Item[]) {
  for (const item of items) {
    const rows = await db.select().from(users).where(eq(users.teamId, item.teamId));
    use(rows);
  }
}
