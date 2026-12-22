exports.up = async function (knex) {
  await knex.raw('CREATE INDEX orders_store_idx ON orders (store_id)');
};
