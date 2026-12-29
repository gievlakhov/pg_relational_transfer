-- +goose NO TRANSACTION
-- +goose Up
CREATE DATABASE source;
CREATE DATABASE target;
CREATE DATABASE traces;

-- +goose Down
DROP DATABASE traces;
DROP DATABASE target;
DROP DATABASE source;
