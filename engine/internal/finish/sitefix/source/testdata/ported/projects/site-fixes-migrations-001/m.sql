SET lock_timeout = '5s';
BEGIN;
ALTER TABLE orders ADD CONSTRAINT orders_store_fk FOREIGN KEY (store_id) REFERENCES stores (id) NOT VALID;
ALTER TABLE orders VALIDATE CONSTRAINT orders_store_fk;
COMMIT;
