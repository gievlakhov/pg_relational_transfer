//go:build e2e

package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

const (
	targetURL    = dbURL + "/target?sslmode=disable"
	httpURL      = "http://127.0.0.1:8080"
	replayURL    = "http://127.0.0.1:8081"
	checkoutPath = "/orders/checkout?user_id=1"
	stateSQL     = `
		SELECT u.balance,
			(SELECT count(*) FROM orders WHERE user_id = u.id),
			(SELECT coalesce(sum(total), 0)::bigint FROM orders WHERE user_id = u.id),
			ARRAY(SELECT product_id FROM cart WHERE user_id = u.id ORDER BY id),
			ARRAY(SELECT quantity FROM cart WHERE user_id = u.id ORDER BY id)
		FROM users u
		WHERE u.id = $1`
	countsSQL = `
		SELECT (SELECT count(*) FROM users),
			(SELECT count(*) FROM orders),
			(SELECT count(*) FROM cart)`
)

type userState struct {
	Balance    int64
	Orders     int64
	Total      int64
	Products   []int64
	Quantities []int32
}

func TestE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	source, err := pgx.Connect(ctx, sourceURL)
	require.NoError(t, err)

	defer source.Close(ctx)

	target, err := pgx.Connect(ctx, targetURL)
	require.NoError(t, err)

	defer target.Close(ctx)

	requireCounts(t, ctx, target, 0, 0, 0)

	initial := readState(t, ctx, source, 1)
	require.Equal(t, userState{Balance: 10000, Products: []int64{1, 2}, Quantities: []int32{1, 2}}, initial)

	other := readState(t, ctx, source, 2)
	require.Equal(t, userState{Balance: 5000, Products: []int64{1}, Quantities: []int32{1}}, other)

	traceID := postCheckout(t, ctx, httpURL)
	after := readState(t, ctx, source, 1)
	require.Equal(t, userState{Balance: 4000, Orders: 1, Total: 6000, Products: []int64{}, Quantities: []int32{}}, after)
	require.Equal(t, other, readState(t, ctx, source, 2))

	migration := filepath.Join(t.TempDir(), "migration.sql")
	runCLI(t, ctx, "run", "--source", sourceURL, "--store", storeURL, "--idle-timeout", "1s")
	runCLI(t, ctx, "get", "--store", storeURL, "--trace-id", traceID, "--format", "sql", "--output", migration)

	sql, err := os.ReadFile(migration)
	require.NoError(t, err)

	_, err = target.Exec(ctx, string(sql))
	require.NoError(t, err)
	require.Equal(t, initial, readState(t, ctx, target, 1))

	requireCounts(t, ctx, target, 1, 0, 2)

	postCheckout(t, ctx, replayURL)
	require.Equal(t, after, readState(t, ctx, target, 1))
}

func requireCounts(t *testing.T, ctx context.Context, db *pgx.Conn, users, orders, items int) {
	t.Helper()

	var userCount, orderCount, itemCount int
	err := db.QueryRow(ctx, countsSQL).Scan(&userCount, &orderCount, &itemCount)
	require.NoError(t, err)
	require.Equal(t, users, userCount)
	require.Equal(t, orders, orderCount)
	require.Equal(t, items, itemCount)
}

func readState(t *testing.T, ctx context.Context, db *pgx.Conn, id int64) userState {
	t.Helper()

	var s userState
	err := db.QueryRow(ctx, stateSQL, id).Scan(&s.Balance, &s.Orders, &s.Total, &s.Products, &s.Quantities)
	require.NoError(t, err)

	return s
}

func postCheckout(t *testing.T, ctx context.Context, baseURL string) string {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+checkoutPath, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

	traceID := resp.Header.Get("X-PG-Trace-ID")
	require.NotEmpty(t, traceID)

	return traceID
}

func runCLI(t *testing.T, ctx context.Context, args ...string) {
	t.Helper()

	cmd := exec.CommandContext(ctx, "go", append([]string{"run", "pg_relational_transfer/collector/cmd"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}
