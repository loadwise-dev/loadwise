// Support desk on TypeORM. Each positive loads every matching ticket for one row, one status or the
// top few; each negative lets the database do that work or reads by key.
import { Column, Entity, PrimaryGeneratedColumn, Repository } from 'typeorm';

@Entity()
export class Ticket {
  @PrimaryGeneratedColumn() id!: number;
  @Column({ unique: true }) reference!: string;
  @Column() status!: string;
  @Column() priority!: number;
}

declare const tickets: Repository<Ticket>;

export async function oldestOpen(queue: string) {
  return (await tickets.find({ where: { queue, status: 'open' }, order: { id: 'ASC' } }))[0]; // expect: orm-first-materialization
}

export async function byReference(reference: string) {
  return (await tickets.findBy({ reference }))[0]; // clean: orm-first-materialization
}

export async function escalated(queue: string) {
  return (await tickets.findBy({ queue })).filter((ticket) => ticket.status === 'escalated'); // expect: orm-filter-materialization
}

export async function escalatedInQuery(queue: string) {
  return tickets.findBy({ queue, status: 'escalated' }); // clean: orm-filter-materialization
}

export async function hottest(queue: string) {
  return (await tickets.findBy({ queue })).sort((left, right) => right.priority - left.priority).slice(0, 5); // expect: orm-top-k-materialization
}

export async function hottestInQuery(queue: string) {
  return tickets.find({ where: { queue }, order: { priority: 'DESC', id: 'ASC' }, take: 5 }); // clean: orm-top-k-materialization
}

export async function hasOpen(queue: string) {
  return (await tickets.countBy({ queue, status: 'open' })) > 0; // expect: orm-count-for-existence
}

export async function hasMany(queue: string) {
  return (await tickets.countBy({ queue, status: 'open' })) > 10; // clean: orm-count-for-existence
}
