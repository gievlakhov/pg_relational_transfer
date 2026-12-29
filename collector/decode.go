package collector

import (
	"context"
	"encoding/json"
	"fmt"

	repl "github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	OperationInsert = "INSERT"
	OperationUpdate = "UPDATE"
	OperationDelete = "DELETE"
)

const (
	tracePrefix      = "pg_relational_transfer"
	keyColumnFlag    = 1
	postgresTrueText = "t"
)

type row map[string]any

type change struct {
	Schema    string   `json:"schema"`
	Table     string   `json:"table"`
	Operation string   `json:"operation"`
	Before    row      `json:"before"`
	After     row      `json:"after"`
	Columns   []column `json:"columns"`
}

type decoder struct {
	relations map[uint32]*repl.RelationMessage
	columns   map[uint32][]column
	xid       uint32
	id        string
	changes   []change
}

func (d *decoder) accept(ctx context.Context, catalog *pgx.Conn, msg repl.Message) error {
	switch m := msg.(type) {
	case *repl.BeginMessage:
		d.xid, d.id, d.changes = m.Xid, "", nil

	case *repl.RelationMessage:
		d.relations[m.RelationID] = m
		delete(d.columns, m.RelationID)

	case *repl.LogicalDecodingMessage:
		if m.Transactional && m.Prefix == tracePrefix {
			var tag struct {
				ID string `json:"trace_id"`
			}

			if err := json.Unmarshal(m.Content, &tag); err != nil || tag.ID == "" {
				return fmt.Errorf("invalid trace marker in xid %d", d.xid)
			}

			if d.id != "" && d.id != tag.ID {
				return fmt.Errorf("conflicting trace IDs in xid %d", d.xid)
			}

			d.id = tag.ID
		}

	case *repl.InsertMessage:
		return d.add(ctx, catalog, m.RelationID, OperationInsert, nil, m.Tuple, false)

	case *repl.UpdateMessage:
		keysOnly := m.OldTupleType == repl.UpdateMessageTupleTypeKey

		return d.add(ctx, catalog, m.RelationID, OperationUpdate, m.OldTuple, m.NewTuple, keysOnly)

	case *repl.DeleteMessage:
		keysOnly := m.OldTupleType == repl.DeleteMessageTupleTypeKey

		return d.add(ctx, catalog, m.RelationID, OperationDelete, m.OldTuple, nil, keysOnly)
	}

	return nil
}

func (d *decoder) add(ctx context.Context, catalog *pgx.Conn, oid uint32, op string, old, next *repl.TupleData, keysOnly bool) error {
	if d.id == "" {
		return nil
	}

	r := d.relations[oid]
	if r == nil {
		return fmt.Errorf("missing relation %d", oid)
	}

	if _, ok := d.columns[oid]; !ok {
		columns, err := loadColumns(ctx, catalog, r)
		if err != nil {
			return fmt.Errorf("metadata for %s.%s: %w", r.Namespace, r.RelationName, err)
		}

		d.columns[oid] = columns
	}

	before := snapshot(r, old, keysOnly, nil)
	after := snapshot(r, next, false, before)

	d.changes = append(d.changes, change{
		Schema:    r.Namespace,
		Table:     r.RelationName,
		Operation: op,
		Before:    before,
		After:     after,
		Columns:   d.columns[oid],
	})

	return nil
}

func snapshot(r *repl.RelationMessage, t *repl.TupleData, keysOnly bool, before row) row {
	if t == nil {
		return nil
	}

	out := row{}
	for i, v := range t.Columns {
		c := r.Columns[i]
		if keysOnly && c.Flags&keyColumnFlag == 0 {
			continue
		}

		switch v.DataType {
		case repl.TupleDataTypeNull:
			out[c.Name] = nil

		case repl.TupleDataTypeToast:
			if value, ok := before[c.Name]; ok {
				out[c.Name] = value
			}

		case repl.TupleDataTypeText:
			s := string(v.Data)

			switch c.DataType {
			case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID:
				out[c.Name] = json.Number(s)

			case pgtype.BoolOID:
				out[c.Name] = s == postgresTrueText

			default:
				out[c.Name] = s
			}
		}
	}

	return out
}
