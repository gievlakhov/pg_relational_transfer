package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pg_relational_transfer/tracer"
)

const (
	createOrderSQL = "INSERT INTO orders(customer) VALUES ($1) RETURNING id"
	chargeUserSQL  = `
		WITH basket AS (
			SELECT sum(p.price * c.quantity)::bigint AS total
			FROM cart c
			JOIN products p ON p.id = c.product_id
			WHERE c.user_id = $1
		)
		UPDATE users u SET balance = u.balance - basket.total
		FROM basket
		WHERE u.id = $1
			AND u.balance >= basket.total
		RETURNING u.name, basket.total`
	checkoutOrderSQL = `
		INSERT INTO orders (user_id, customer, total)
		VALUES ($1, $2, $3)
		RETURNING id`
	clearCartSQL = "DELETE FROM cart WHERE user_id = $1"
)

func main() {
	pool, err := pgxpool.New(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}

	defer pool.Close()

	db := tracer.Wrap(pool)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)

			return
		}

		w.WriteHeader(http.StatusOK)
	})

	mux.HandleFunc("POST /orders/checkout", checkout(db))
	mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var id int64

		err := db.InTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, createOrderSQL, r.URL.Query().Get("customer")).Scan(&id)
		})
		if err != nil {
			log.Print(err)
			http.Error(w, "insert failed", 500)

			return
		}

		fmt.Fprintf(w, "order=%d trace_id=%s\n", id, tracer.TraceID(ctx))
	})

	s := http.Server{
		Addr:              ":8080",
		Handler:           tracer.Middleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Print(s.ListenAndServe())
}

type transactor interface {
	InTx(context.Context, func(pgx.Tx) error) error
}

func checkout(db transactor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, err := strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64)
		if err != nil || userID <= 0 {
			http.Error(w, "invalid user_id", http.StatusBadRequest)

			return
		}

		ctx := r.Context()
		var orderID, total int64
		err = db.InTx(ctx, func(tx pgx.Tx) error {
			var name string
			if err := tx.QueryRow(ctx, chargeUserSQL, userID).Scan(&name, &total); err != nil {
				return err
			}

			if err := tx.QueryRow(ctx, checkoutOrderSQL, userID, name, total).Scan(&orderID); err != nil {
				return err
			}

			result, err := tx.Exec(ctx, clearCartSQL, userID)
			if err != nil {
				return err
			}

			if result.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}

			return nil
		})
		if err != nil {
			if err == pgx.ErrNoRows {
				http.Error(w, "checkout unavailable", http.StatusConflict)

				return
			}

			log.Print(err)
			http.Error(w, "checkout failed", http.StatusInternalServerError)

			return
		}

		fmt.Fprintf(w, "order=%d total=%d trace_id=%s\n", orderID, total, tracer.TraceID(ctx))
	}
}
