-- +goose Up
CREATE PUBLICATION pgrt_publication
FOR TABLE users, products, cart, orders
WITH (publish = 'insert,update,delete');

-- +goose Down
DROP PUBLICATION pgrt_publication;
