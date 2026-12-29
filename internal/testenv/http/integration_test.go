//go:build integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"pg_relational_transfer/collector"
	"pg_relational_transfer/tracer"
)

func TestIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, sourceURL)
	require.NoError(t, err)

	defer pool.Close()

	db := tracer.Wrap(pool)

	dst, err := pgx.Connect(ctx, storeURL)
	require.NoError(t, err)

	defer dst.Close(ctx)

	h := tracer.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		id := tracer.TraceID(ctx)

		if _, err := db.Exec(ctx, "insert into orders(customer) values ($1)", id); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)

			return
		}

		abort := errors.New("rollback")
		err := db.InTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "delete from orders where customer=$1", id); err != nil {
				return err
			}

			return abort
		})
		if !errors.Is(err, abort) {
			http.Error(w, fmt.Sprintf("rollback: %v", err), http.StatusInternalServerError)

			return
		}

		err = db.InTx(ctx, func(tx pgx.Tx) error {
			var n int64

			err := tx.QueryRow(ctx,
				"update orders set customer='changed' where customer=$1 returning id",
				id,
			).Scan(&n)
			if err != nil {
				return err
			}

			_, err = tx.Exec(ctx, "delete from orders where id=$1", n)

			return err
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))

	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/orders", nil))

			responses <- w
		}()
	}

	first, second := <-responses, <-responses
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	require.Equal(t, http.StatusOK, second.Code, second.Body.String())

	a, b := first.Header().Get(tracer.HTTPTraceIDHeader), second.Header().Get(tracer.HTTPTraceIDHeader)
	require.NotEmpty(t, a)
	require.NotEmpty(t, b)
	require.NotEqual(t, a, b)

	migrationID := a + "-migration"
	customer := "O'Brien\\test\n" + a
	var orderID int64
	err = pool.QueryRow(ctx, "insert into orders(customer) values ($1) returning id", customer).Scan(&orderID)
	require.NoError(t, err)

	defer pool.Exec(context.Background(), "delete from orders where id=$1", orderID)

	request := tracer.WithTraceID(ctx, migrationID)
	_, err = db.Exec(request, "update orders set customer='updated' where id=$1", orderID)
	require.NoError(t, err)

	_, err = db.Exec(request, "delete from orders where id=$1", orderID)
	require.NoError(t, err)

	for i := range 2 {
		barrier := fmt.Sprintf("%s-end-%d", a, i)

		err := db.InTx(tracer.WithTraceID(ctx, barrier), func(tx pgx.Tx) error {
			var n int64

			if err := tx.QueryRow(ctx, "insert into orders(customer) values ('end') returning id").Scan(&n); err != nil {
				return err
			}

			_, err := tx.Exec(ctx, "delete from orders where id=$1", n)

			return err
		})
		require.NoError(t, err)

		if i == 0 {
			consumeThrough(t, ctx, dst, barrier)
		} else {
			consumeUntilIdle(t, ctx, pool, dst, barrier)
		}

		for _, id := range []string{a, b} {
			body, err := collector.Get(ctx, dst, id)
			require.NoError(t, err)

			var result struct {
				Changes []struct {
					Operation     string
					Before, After map[string]any
				}
			}

			require.NoError(t, json.Unmarshal(body, &result))
			require.Len(t, result.Changes, 3)

			insert, update, deletion := result.Changes[0], result.Changes[1], result.Changes[2]

			require.Equal(t, collector.OperationInsert, insert.Operation)
			require.Equal(t, id, insert.After["customer"])

			require.Equal(t, collector.OperationUpdate, update.Operation)
			require.Equal(t, id, update.Before["customer"])
			require.Equal(t, "changed", update.After["customer"])

			require.Equal(t, collector.OperationDelete, deletion.Operation)
			require.Equal(t, "changed", deletion.Before["customer"])
			require.Nil(t, deletion.After)
		}
	}

	empty, err := collector.Migration(ctx, dst, a)
	require.NoError(t, err)
	require.Equal(t, "BEGIN;\nCOMMIT;\n", string(empty))

	sql, err := collector.Migration(ctx, dst, migrationID)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, string(sql))
	require.NoError(t, err)

	var restored string
	err = pool.QueryRow(ctx, "select customer from orders where id=$1", orderID).Scan(&restored)
	require.NoError(t, err)
	require.Equal(t, customer, restored)
}

func consumeUntilIdle(t *testing.T, ctx context.Context, pool *pgxpool.Pool, dst *pgx.Conn, id string) {
	t.Helper()

	const idleTimeout = 200 * time.Millisecond
	start := time.Now()
	require.NoError(t, collector.RunWithIdleTimeout(ctx, sourceURL, dst, idleTimeout))
	require.GreaterOrEqual(t, time.Since(start), idleTimeout)

	var commitLSN string
	err := dst.QueryRow(ctx, "select commit_lsn::text from pgrt_transactions where trace_id=$1", id).Scan(&commitLSN)
	require.NoError(t, err)

	var confirmed bool
	err = pool.QueryRow(ctx, `
		select confirmed_flush_lsn >= $1::pg_lsn
		from pg_replication_slots where slot_name = 'pgrt_slot'`, commitLSN).Scan(&confirmed)
	require.NoError(t, err)
	require.Truef(t, confirmed, "slot did not confirm %s before shutdown", commitLSN)
}

func consumeThrough(t *testing.T, ctx context.Context, reader *pgx.Conn, id string) {
	t.Helper()

	writer, err := pgx.Connect(ctx, storeURL)
	require.NoError(t, err)

	defer writer.Close(ctx)

	run, stop := context.WithCancel(ctx)
	defer stop()

	done := make(chan error, 1)
	go func() {
		done <- collector.RunWithIdleTimeout(run, sourceURL, writer, 0)
	}()

	for {
		select {
		case err := <-done:
			require.Failf(t, "collector stopped before the last transaction", "error: %v", err)

		case <-time.After(25 * time.Millisecond):
			var found bool
			err := reader.QueryRow(ctx, "select exists(select from pgrt_transactions where trace_id=$1)", id).Scan(&found)
			if err == nil && found {
				stop()
				<-done

				return
			}
		}
	}
}
