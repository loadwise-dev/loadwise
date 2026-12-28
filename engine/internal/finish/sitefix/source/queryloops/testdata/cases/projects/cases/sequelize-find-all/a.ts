import { Model } from 'sequelize';
export async function run(items: Item[]) {
  for (const item of items) {
    const list = await User.findAll({ where: { teamId: item.id }, order: [['id', 'ASC']] });
    use(list);
  }
}
