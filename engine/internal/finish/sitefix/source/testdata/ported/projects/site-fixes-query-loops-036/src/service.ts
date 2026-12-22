import { Repository } from 'typeorm';
type Order = { userId: number };
declare const userRepository: Repository<{ id: number }>;
export async function load(orders: Order[]) {
  for (const order of orders) {
    const user = await userRepository.findOneBy({ id: order.userId });
    console.log(user);
  }
}