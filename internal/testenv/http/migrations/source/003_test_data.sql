-- +goose Up
INSERT INTO users (id, name, balance)
VALUES
    (1, 'Ivan', 10000),
    (2, 'Alex', 5000);

INSERT INTO cart (id, user_id, product_id, quantity)
VALUES
    (1, 1, 1, 1),
    (2, 1, 2, 2),
    (3, 2, 1, 1);

-- +goose Down
TRUNCATE orders, cart, users RESTART IDENTITY;
