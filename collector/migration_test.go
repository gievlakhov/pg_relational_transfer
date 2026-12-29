package collector

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInitialRows(t *testing.T) {
	columns := []column{
		{Name: "tenant", PrimaryKey: true},
		{Name: "id", PrimaryKey: true, Identity: identityAlways},
		{Name: `a"b`},
	}

	original := row{"tenant": "a", "id": int64(9007199254740993), `a"b`: "O'Brien\\a\nb"}
	modified := row{"tenant": "a", "id": original["id"], `a"b`: "changed"}
	moved := row{"tenant": "b", "id": original["id"], `a"b`: "moved"}
	deleted := row{"tenant": "c", "id": original["id"], `a"b`: nil}
	created := row{"tenant": "d", "id": original["id"], `a"b`: "new"}

	transactions := [][]change{
		{
			{Operation: OperationUpdate, Before: original, After: modified},
			{Operation: OperationDelete, Before: deleted},
			{Operation: OperationInsert, After: created},
		},
		{
			{Operation: OperationUpdate, Before: modified, After: moved},
			{Operation: OperationDelete, Before: moved},
			{Operation: OperationInsert, After: deleted},
			{Operation: OperationDelete, Before: created},
		},
	}

	var sql bytes.Buffer
	seen := make(map[rowKey]bool)
	for _, changes := range transactions {
		for i := range changes {
			changes[i].Schema = "public"
			changes[i].Table = "order"
			changes[i].Columns = columns
		}

		body, err := json.Marshal(changes)
		require.NoError(t, err)
		require.NoError(t, appendTransaction(&sql, seen, body))
	}

	want := `INSERT INTO "public"."order" ("tenant", "id", "a""b") OVERRIDING SYSTEM VALUE VALUES (E'a', 9007199254740993, E'O''Brien\\a\nb');` + "\n" +
		`INSERT INTO "public"."order" ("tenant", "id", "a""b") OVERRIDING SYSTEM VALUE VALUES (E'c', 9007199254740993, NULL);` + "\n"

	require.Equal(t, want, sql.String())
}

func TestIncompleteSnapshot(t *testing.T) {
	columns := []column{{Name: "id", PrimaryKey: true}, {Name: "name"}}
	tests := []struct {
		columns []column
		before  row
		want    string
	}{
		{nil, nil, "missing table metadata"},
		{columns, nil, "missing before image"},
		{columns, row{"id": "1"}, "missing before value"},
		{columns, row{"name": "abc"}, "missing primary key"},
		{[]column{{Name: "name"}}, row{"name": "abc"}, "no primary key"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			c := change{Operation: OperationDelete, Before: tt.before, Columns: tt.columns}
			err := c.appendInitialRow(new(bytes.Buffer), make(map[rowKey]bool))
			require.ErrorContains(t, err, tt.want)
		})
	}
}
