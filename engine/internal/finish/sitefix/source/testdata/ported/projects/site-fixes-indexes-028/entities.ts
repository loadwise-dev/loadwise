import { Column, Entity, Index } from 'typeorm';

@Index('students_idx', ['queueId'])
@Entity('tickets')
export class Ticket {
  @Index('students_idx')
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
