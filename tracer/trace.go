package tracer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

const (
	Prefix = "pg_relational_transfer"

	HTTPTraceIDHeader = "X-PG-Trace-ID"
	GRPCTraceIDHeader = "x-pg-trace-id"
)

type key struct{}

func WithTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, key{}, id)
}

func TraceID(ctx context.Context) string {
	id, _ := ctx.Value(key{}).(string)

	return id
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])

	return hex.EncodeToString(b[:])
}

func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newID()
		w.Header().Set(HTTPTraceIDHeader, id)

		next.ServeHTTP(w, r.WithContext(WithTraceID(r.Context(), id)))
	})
}

func UnaryServerInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		id := newID()
		if err := grpc.SetHeader(ctx, metadata.Pairs(GRPCTraceIDHeader, id)); err != nil {
			return nil, err
		}

		return handler(WithTraceID(ctx, id), req)
	}
}

type db struct {
	pool *pgxpool.Pool
}

func Wrap(pool *pgxpool.Pool) *db {
	return &db{pool: pool}
}

func rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_ = tx.Rollback(ctx)
}

func (d *db) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}

	id := TraceID(ctx)
	if id == "" {
		return tx, nil
	}

	body, _ := json.Marshal(map[string]string{
		"trace_id": id,
	})

	_, err = tx.Exec(ctx,
		"SELECT pg_logical_emit_message(true, $1::text, $2::text)",
		Prefix,
		string(body),
	)
	if err != nil {
		rollback(tx)

		return nil, err
	}

	return tx, nil
}

func (d *db) InTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := d.Begin(ctx)
	if err != nil {
		return err
	}

	defer rollback(tx)

	if err := fn(tx); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (d *db) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if TraceID(ctx) == "" {
		return d.pool.Exec(ctx, sql, args...)
	}

	var tag pgconn.CommandTag
	err := d.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		tag, err = tx.Exec(ctx, sql, args...)

		return err
	})

	return tag, err
}
