-- +goose NO TRANSACTION
-- +goose Up
SELECT pg_create_logical_replication_slot('pgrt_slot', 'pgoutput')
WHERE NOT EXISTS (
    SELECT 1 FROM pg_replication_slots WHERE slot_name = 'pgrt_slot'
);

-- +goose Down
SELECT pg_drop_replication_slot(slot_name)
FROM pg_replication_slots
WHERE slot_name = 'pgrt_slot'
    AND database = current_database();
