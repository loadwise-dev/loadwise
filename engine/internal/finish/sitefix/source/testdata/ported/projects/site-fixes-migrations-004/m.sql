ALTER TABLE orders ALGORITHM=COPY, ADD INDEX by_id (id) /* keep this */
;
SELECT 1;
