export async function run(items: Item[]) {
  for (const item of items) {
    const user = await Élève.findById(item.id);
    use(user);
  }
}
