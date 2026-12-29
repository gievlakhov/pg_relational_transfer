package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	repl "github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

const (
	replicationSlotName = "pgrt_slot"
	replicationParam    = "replication"
	replicationMode     = "database"
	feedbackInterval    = 5 * time.Second
	DefaultIdleTimeout  = 30 * time.Second
)

const (
	initStorageSQL = `
	CREATE TABLE IF NOT EXISTS pgrt_transactions (
		commit_lsn pg_lsn PRIMARY KEY,
		trace_id text NOT NULL,
		xid bigint NOT NULL,
		committed_at timestamptz NOT NULL,
		changes jsonb NOT NULL
	);

	CREATE INDEX IF NOT EXISTS pgrt_trace ON pgrt_transactions(trace_id, commit_lsn)`

	insertTransactionSQL = `
	INSERT INTO pgrt_transactions (commit_lsn, trace_id, xid, committed_at, changes)
	VALUES ($1, $2, $3, $4, $5)
	ON CONFLICT (commit_lsn) DO NOTHING`

	getTraceSQL = `
	SELECT jsonb_build_object(
		'trace_id', $1::text,
		'changes', coalesce(jsonb_agg(
			(item - 'columns') || jsonb_build_object(
				'xid', xid,
				'commit_lsn', commit_lsn,
				'committed_at', committed_at
			) ORDER BY commit_lsn, pos
		), '[]'::jsonb)
	)
	FROM pgrt_transactions, jsonb_array_elements(changes) WITH ORDINALITY AS c(item, pos)
	WHERE trace_id = $1`
)

func Run(ctx context.Context, source string, dst *pgx.Conn) error {
	return RunWithIdleTimeout(ctx, source, dst, DefaultIdleTimeout)
}

func RunWithIdleTimeout(ctx context.Context, source string, dst *pgx.Conn, idleTimeout time.Duration) error {
	if idleTimeout < 0 {
		return errors.New("idle timeout cannot be negative")
	}

	cfg, err := pgconn.ParseConfig(source)
	if err != nil {
		return err
	}

	cfg.RuntimeParams[replicationParam] = replicationMode

	conn, err := pgconn.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}

	defer conn.Close(context.Background())

	catalog, err := pgx.Connect(ctx, source)
	if err != nil {
		return err
	}

	defer catalog.Close(context.Background())

	_, err = dst.Exec(ctx, initStorageSQL)
	if err != nil {
		return err
	}

	err = repl.StartReplication(ctx, conn, replicationSlotName, 0, repl.StartReplicationOptions{
		PluginArgs: []string{
			"proto_version '1'",
			"publication_names 'pgrt_publication'",
			"messages 'true'",
		},
	})
	if err != nil {
		return err
	}

	return consume(ctx, conn, catalog, dst, idleTimeout)
}

func consume(ctx context.Context, conn *pgconn.PgConn, catalog, dst *pgx.Conn, idleTimeout time.Duration) error {
	d := decoder{
		relations: make(map[uint32]*repl.RelationMessage),
		columns:   make(map[uint32][]column),
	}

	var durable repl.LSN
	var inTransaction bool
	idleDeadline := time.Now().Add(idleTimeout)
	nextFeedback := time.Now().Add(feedbackInterval)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		idleEnabled := idleTimeout > 0 && !inTransaction
		if idleEnabled && !time.Now().Before(idleDeadline) {
			return finishReplication(ctx, conn, durable)
		}

		if !time.Now().Before(nextFeedback) {
			err := repl.SendStandbyStatusUpdate(ctx, conn, repl.StandbyStatusUpdate{WALWritePosition: durable})
			if err != nil {
				return err
			}

			nextFeedback = time.Now().Add(feedbackInterval)
		}

		deadline := nextFeedback
		if idleEnabled && idleDeadline.Before(deadline) {
			deadline = idleDeadline
		}

		readCtx, cancel := context.WithDeadline(ctx, deadline)
		raw, err := conn.ReceiveMessage(readCtx)
		cancel()

		if pgconn.Timeout(err) {
			continue
		}

		if err != nil {
			return err
		}

		switch m := raw.(type) {
		case *pgproto3.ErrorResponse:
			return pgconn.ErrorResponseToPgError(m)

		case *pgproto3.CopyDone:
			return errors.New("replication ended")

		case *pgproto3.CopyData:
			switch m.Data[0] {
			case repl.PrimaryKeepaliveMessageByteID:
				k, err := repl.ParsePrimaryKeepaliveMessage(m.Data[1:])
				if err != nil {
					return err
				}

				if k.ReplyRequested {
					nextFeedback = time.Time{}
				}

			case repl.XLogDataByteID:
				x, err := repl.ParseXLogData(m.Data[1:])
				if err != nil {
					return err
				}

				msg, err := repl.Parse(x.WALData)
				if err != nil {
					return err
				}

				if _, ok := msg.(*repl.BeginMessage); ok {
					inTransaction = true
				}

				commit, ok := msg.(*repl.CommitMessage)
				if !ok {
					if err := d.accept(ctx, catalog, msg); err != nil {
						return err
					}

					continue
				}

				if err := d.save(ctx, dst, commit); err != nil {
					return err
				}

				durable = commit.TransactionEndLSN
				inTransaction = false
				idleDeadline = time.Now().Add(idleTimeout)

			default:
				return fmt.Errorf("unexpected replication packet %q", m.Data[0])
			}
		}
	}
}

func finishReplication(ctx context.Context, conn *pgconn.PgConn, durable repl.LSN) error {
	if err := conn.Conn().SetDeadline(time.Now().Add(feedbackInterval)); err != nil {
		return err
	}

	if durable != 0 {
		status := repl.StandbyStatusUpdate{WALWritePosition: durable}
		if err := repl.SendStandbyStatusUpdate(ctx, conn, status); err != nil {
			return err
		}
	}

	_, err := repl.SendStandbyCopyDone(ctx, conn)

	return err
}

func (d *decoder) save(ctx context.Context, dst *pgx.Conn, commit *repl.CommitMessage) error {
	if len(d.changes) == 0 {
		return nil
	}

	body, err := json.Marshal(d.changes)
	if err != nil {
		return err
	}

	_, err = dst.Exec(ctx, insertTransactionSQL,
		commit.CommitLSN.String(),
		d.id,
		int64(d.xid),
		commit.CommitTime,
		body,
	)

	d.changes = nil

	return err
}

func Get(ctx context.Context, dst *pgx.Conn, id string) ([]byte, error) {
	var body []byte
	err := dst.QueryRow(ctx, getTraceSQL, id).Scan(&body)

	return body, err
}
