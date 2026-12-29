package collector

import (
	"context"
	"fmt"

	repl "github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5"
)

const columnsSQL = `
	SELECT a.attname, a.atttypid, pg_catalog.format_type(a.atttypid, a.atttypmod),
		a.attidentity::text, COALESCE(a.attnum = ANY(pk.conkey), false)
	FROM pg_catalog.pg_attribute a
	JOIN pg_catalog.pg_class t ON t.oid = a.attrelid
	JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace
	LEFT JOIN pg_catalog.pg_constraint pk
		ON pk.conrelid = t.oid AND pk.contype = 'p'
	WHERE t.oid = $1
		AND n.nspname = $2
		AND t.relname = $3
		AND a.attnum > 0
		AND NOT a.attisdropped
		AND a.attgenerated = ''
	ORDER BY a.attnum`

const identityAlways = "a"

type column struct {
	Name       string `json:"name"`
	TypeOID    uint32 `json:"type_oid"`
	Type       string `json:"type"`
	Identity   string `json:"identity,omitempty"`
	PrimaryKey bool   `json:"primary_key,omitempty"`
}

func loadColumns(ctx context.Context, catalog *pgx.Conn, r *repl.RelationMessage) ([]column, error) {
	rows, err := catalog.Query(ctx, columnsSQL, r.RelationID, r.Namespace, r.RelationName)
	if err != nil {
		return nil, err
	}

	columns, err := pgx.CollectRows(rows, pgx.RowToStructByPos[column])
	if err != nil {
		return nil, err
	}

	if len(columns) == 0 {
		return nil, fmt.Errorf("table missing or has no writable columns")
	}

	types := make(map[string]uint32, len(columns))
	for _, c := range columns {
		types[c.Name] = c.TypeOID
	}

	for _, field := range r.Columns {
		if types[field.Name] != field.DataType {
			return nil, fmt.Errorf("catalog mismatch for column %q", field.Name)
		}
	}

	return columns, nil
}
