import { defineContract, sqlite3_39, sqliteDriver } from '@prisma/orm-sqlite/contract-builder';

export const contract = defineContract(
  { requiredCapabilities: [...sqlite3_39, ...sqliteDriver] },
  ({ field, model, type }) => ({
    models: {
      Post: model('Post', {
        fields: {
          id: field.column(type.Int()).id(),
          views: field.column(type.Int()),
          title: field.column(type.String()),
        },
      }),
    },
  }),
);
