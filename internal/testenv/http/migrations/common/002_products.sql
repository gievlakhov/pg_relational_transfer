-- +goose Up
INSERT INTO products (id, name, price)
VALUES
    (1, 'Keyboard', 3000),
    (2, 'Mouse', 1500);

-- +goose Down
TRUNCATE orders, cart, users, products RESTART IDENTITY;
