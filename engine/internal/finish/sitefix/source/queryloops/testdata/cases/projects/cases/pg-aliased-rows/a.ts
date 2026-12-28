export async function run(users: User[]) {
  for (const user of users) {
    const { rows: orders } = await pool.query('SELECT id, o_items.User_Id FROM public.o_items WHERE User_Id = $1', [user.id]);
    use(orders);
  }
}
