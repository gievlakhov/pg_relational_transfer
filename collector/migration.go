package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

const migrationChangesSQL = `
	SELECT changes FROM pgrt_transactions
	WHERE trace_id = $1
	ORDER BY commit_lsn`

const (
	migrationBeginSQL   = "BEGIN;\n"
	migrationCommitSQL  = "COMMIT;\n"
	insertRowSQL        = "INSERT INTO %s (%s)%s VALUES (%s);\n"
	overrideIdentitySQL = " OVERRIDING SYSTEM VALUE"
	sqlListSeparator    = ", "
	sqlNull             = "NULL"
	sqlTrue             = "TRUE"
	sqlFalse            = "FALSE"
	sqlTextLiteral      = "E'%s'"
)

type rowKey struct {
	schema string
	table  string
	values string
}

func Migration(ctx context.Context, dst *pgx.Conn, traceID string) ([]byte, error) {
	rows, err := dst.Query(ctx, migrationChangesSQL, traceID)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	var sql bytes.Buffer
	sql.WriteString(migrationBeginSQL)

	seen := make(map[rowKey]bool)
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}

		if err := appendTransaction(&sql, seen, body); err != nil {
			return nil, err
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	if rows.CommandTag().RowsAffected() == 0 {
		return nil, fmt.Errorf("no recorded changes for trace %q", traceID)
	}

	sql.WriteString(migrationCommitSQL)

	return sql.Bytes(), nil
}

func appendTransaction(sql *bytes.Buffer, seen map[rowKey]bool, body []byte) error {
	var changes []change
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&changes); err != nil {
		return err
	}

	for i := range changes {
		c := &changes[i]
		if err := c.appendInitialRow(sql, seen); err != nil {
			return fmt.Errorf("%s.%s (%s): %w", c.Schema, c.Table, c.Operation, err)
		}
	}

	return nil
}

func (c *change) appendInitialRow(sql *bytes.Buffer, seen map[rowKey]bool) error {
	if len(c.Columns) == 0 {
		return errors.New("missing table metadata; capture a new trace")
	}

	switch c.Operation {
	case OperationInsert:
		return c.markAfter(seen)

	case OperationUpdate, OperationDelete:
		if c.Before == nil {
			return errors.New("missing before image; capture with REPLICA IDENTITY FULL")
		}

		key, err := c.key(c.Before)
		if err != nil {
			return err
		}

		if !seen[key] {
			if err := c.writeInsert(sql); err != nil {
				return err
			}

			seen[key] = true
		}

	default:
		return fmt.Errorf("unknown operation %q", c.Operation)
	}

	if c.Operation == OperationUpdate {
		return c.markAfter(seen)
	}

	return nil
}

func (c *change) markAfter(seen map[rowKey]bool) error {
	key, err := c.key(c.After)
	if err != nil {
		return err
	}

	seen[key] = true

	return nil
}

func (c *change) key(snapshot row) (rowKey, error) {
	var values []any
	for _, col := range c.Columns {
		if !col.PrimaryKey {
			continue
		}

		v, ok := snapshot[col.Name]
		if !ok || v == nil {
			return rowKey{}, fmt.Errorf("missing primary key column %q", col.Name)
		}

		values = append(values, v)
	}

	if len(values) == 0 {
		return rowKey{}, errors.New("table has no primary key")
	}

	key, err := json.Marshal(values)
	if err != nil {
		return rowKey{}, err
	}

	return rowKey{schema: c.Schema, table: c.Table, values: string(key)}, nil
}

func (c *change) writeInsert(sql *bytes.Buffer) error {
	var names, values []string
	var override string
	for _, col := range c.Columns {
		v, ok := c.Before[col.Name]
		if !ok {
			return fmt.Errorf("missing before value for %q; capture with REPLICA IDENTITY FULL and all columns published", col.Name)
		}

		literal, err := sqlLiteral(v)
		if err != nil {
			return fmt.Errorf("column %q: %w", col.Name, err)
		}

		names = append(names, pgx.Identifier{col.Name}.Sanitize())
		values = append(values, literal)
		if col.Identity == identityAlways {
			override = overrideIdentitySQL
		}
	}

	table := pgx.Identifier{c.Schema, c.Table}.Sanitize()
	fmt.Fprintf(sql, insertRowSQL,
		table,
		strings.Join(names, sqlListSeparator),
		override,
		strings.Join(values, sqlListSeparator),
	)

	return nil
}

var escapeText = strings.NewReplacer(
	`\`, `\\`,
	"'", "''",
	"\n", `\n`,
	"\r", `\r`,
)

func sqlLiteral(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return sqlNull, nil

	case bool:
		if v {
			return sqlTrue, nil
		}

		return sqlFalse, nil

	case json.Number:
		if _, err := v.Int64(); err != nil {
			return "", err
		}

		return v.String(), nil

	case string:
		return fmt.Sprintf(sqlTextLiteral, escapeText.Replace(v)), nil

	default:
		return "", fmt.Errorf("unsupported snapshot value %T", value)
	}
}
