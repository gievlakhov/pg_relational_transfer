//go:build integration || e2e

package main

const (
	dbURL     = "postgres://postgres:demo@127.0.0.1:55432"
	sourceURL = dbURL + "/source?sslmode=disable"
	storeURL  = dbURL + "/traces?sslmode=disable"
)
