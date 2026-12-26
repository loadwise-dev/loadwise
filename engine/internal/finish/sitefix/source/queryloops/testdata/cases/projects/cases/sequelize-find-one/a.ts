import { Model } from 'sequelize';
export async function run(items: Item[]) {
  for (const item of items) {
    const user = await User.findOne({ where: { email: item.email }, raw: true });
    use(user);
  }
}
