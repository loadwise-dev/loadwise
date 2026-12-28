import { Column, Entity, Index, JoinColumn, ManyToOne } from 'typeorm';

@Entity('reports')
export class Report {
  @Column({ type: 'uuid', nullable: true }) approvedById!: string | null;
  @ManyToOne(() => User)
  @JoinColumn({ name: 'approvedById' })
  approvedBy!: User | null;

  @ManyToOne(() => User)
  @JoinColumn({ name: 'ownerId', foreignKeyConstraintName: 'fk_owner' })
  owner?: User | null;
}
