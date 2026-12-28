export async function run(items: Item[]) {
  for (const item of items) {
    const user = await UserModel.findOne({ email: item.email }).lean();
    use(user);
  }
}
