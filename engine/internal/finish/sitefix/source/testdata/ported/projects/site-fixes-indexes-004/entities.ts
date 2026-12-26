import { Column, Entity } from 'typeorm';

@Entity('tickets')
export class Ticket {
  @Column({ type: 'uuid' })
  ownerId!: string;

  @Column({ type: 'uuid' })
  queueId!: string;

  @Column({ type: 'varchar', length: 255 })
  description!: string;

  @Column('text')
  summaryText!: string;

  @Column({ type: 'varchar', length: 64 })
  status!: string;
}
