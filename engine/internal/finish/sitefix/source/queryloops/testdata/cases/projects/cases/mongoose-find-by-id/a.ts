export async function run(items: Item[]) {
  for (const item of items) {
    const user = await models.Bus.findById(item.id);
    use(user);
  }
}
