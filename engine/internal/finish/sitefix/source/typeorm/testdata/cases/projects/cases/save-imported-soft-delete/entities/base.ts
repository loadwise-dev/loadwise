@Entity()
export class Base {
  @DeleteDateColumn() deletedAt!: Date;
}
