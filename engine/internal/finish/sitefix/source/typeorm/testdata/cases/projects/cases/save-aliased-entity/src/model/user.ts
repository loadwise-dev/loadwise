@Entity()
export class User {
  @Column() name!: string;
  @DeleteDateColumn() deletedAt!: Date;
}
