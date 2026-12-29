-- +goose Up
CREATE TABLE users (
    id bigint PRIMARY KEY,
    name text NOT NULL,
    balance bigint NOT NULL CHECK (balance >= 0)
);

CREATE TABLE products (
    id bigint PRIMARY KEY,
    name text NOT NULL,
    price bigint NOT NULL CHECK (price > 0)
);

CREATE TABLE cart (
    id bigint PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users(id),
    product_id bigint NOT NULL REFERENCES products(id),
    quantity integer NOT NULL CHECK (quantity > 0)
);

CREATE TABLE orders (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    customer text NOT NULL,
    user_id bigint REFERENCES users(id),
    total bigint CHECK (total > 0)
);

ALTER TABLE users REPLICA IDENTITY FULL;
ALTER TABLE products REPLICA IDENTITY FULL;
ALTER TABLE cart REPLICA IDENTITY FULL;
ALTER TABLE orders REPLICA IDENTITY FULL;

-- +goose Down
DROP TABLE orders, cart, products, users;
