
    interface ColumnBuilder { notNull(): ColumnBuilder; default(value: boolean): ColumnBuilder }
    declare function pgTable<Columns>(name: string, columns: Columns): Columns;
    declare function boolean(name: string): ColumnBuilder;
    export const packages = pgTable('packages', {
      mostPopular: boolean('most_popular').default(false).notNull(),
      featured: boolean('featured').default(false),
    });