import { Repository } from 'typeorm';
export async function run(items: Item[]) {
  for (const item of items) {
    const result = await userRepository.count({ where: { teamId: item.teamId } });
    use(result);
  }
}
