package collector

import (
	"encoding/json"
	"testing"

	repl "github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestSnapshot(t *testing.T) {
	r := &repl.RelationMessage{Columns: []*repl.RelationMessageColumn{
		{Name: "id", Flags: keyColumnFlag, DataType: pgtype.Int8OID},
		{Name: "body"},
		{Name: "nullable"},
	}}

	tuple := &repl.TupleData{Columns: []*repl.TupleDataColumn{
		{DataType: repl.TupleDataTypeText, Data: []byte("9223372036854775807")},
		{DataType: repl.TupleDataTypeToast},
		{DataType: repl.TupleDataTypeNull},
	}}

	got := snapshot(r, tuple, false, row{"body": "old"})
	require.Equal(t, row{
		"id":       json.Number("9223372036854775807"),
		"body":     "old",
		"nullable": nil,
	}, got)

	key := snapshot(r, tuple, true, nil)
	require.Equal(t, row{"id": got["id"]}, key)
}
