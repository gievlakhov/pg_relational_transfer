package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"

	"pg_relational_transfer/collector"
)

const (
	runCommand = "run"
	getCommand = "get"

	formatJSON = "json"
	formatSQL  = "sql"

	runUsage = "collector " + runCommand + " --source URL --store URL [--idle-timeout DURATION]"
	getUsage = "collector " + getCommand + " --store URL --trace-id ID [--format json|sql] [--output FILE]"
	usage    = "usage: " + runUsage + " | " + getUsage
)

var (
	runFlags       = newCommandFlags(runCommand, runUsage)
	runSource      = runFlags.String("source", "", "source PostgreSQL URL")
	runStore       = runFlags.String("store", "", "trace storage PostgreSQL URL")
	runIdleTimeout = runFlags.Duration("idle-timeout", collector.DefaultIdleTimeout, "stop after inactivity (0 disables automatic shutdown)")

	getFlags   = newCommandFlags(getCommand, getUsage)
	getStore   = getFlags.String("store", "", "trace storage PostgreSQL URL")
	getTraceID = getFlags.String("trace-id", "", "trace ID to retrieve")
	getFormat  = getFlags.String("format", formatJSON, "output format: json (history) or sql (pre-request migration)")
	getOutput  = getFlags.String("output", "", "write to a file instead of stdout")
)

func newCommandFlags(command, synopsis string) *flag.FlagSet {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "usage:", synopsis)
		flags.PrintDefaults()
	}

	return flags
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	err := run(ctx, os.Args[1:])
	if err != nil && !errors.Is(err, flag.ErrHelp) && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}

	switch args[0] {
	case runCommand:
		return runCollector(ctx, args[1:])

	case getCommand:
		return getTrace(ctx, args[1:])

	default:
		return errors.New(usage)
	}
}

func parseRunArgs(args []string) (sourceURL, storeURL string, err error) {
	*runSource, *runStore = "", ""
	*runIdleTimeout = collector.DefaultIdleTimeout
	if err := runFlags.Parse(args); err != nil {
		return "", "", err
	}

	if runFlags.NArg() != 0 {
		return "", "", fmt.Errorf("usage: %s", runUsage)
	}

	if strings.TrimSpace(*runSource) == "" {
		return "", "", fmt.Errorf("--source is required for %s", runCommand)
	}

	if strings.TrimSpace(*runStore) == "" {
		return "", "", errors.New("--store is required")
	}

	if *runIdleTimeout < 0 {
		return "", "", errors.New("--idle-timeout cannot be negative")
	}

	return *runSource, *runStore, nil
}

func parseGetArgs(args []string) (storeURL, traceID string, err error) {
	*getStore, *getTraceID, *getOutput = "", "", ""
	*getFormat = formatJSON
	if err := getFlags.Parse(args); err != nil {
		return "", "", err
	}

	if strings.TrimSpace(*getStore) == "" {
		return "", "", errors.New("--store is required")
	}

	if getFlags.NArg() != 0 {
		return "", "", fmt.Errorf("usage: %s", getUsage)
	}

	if strings.TrimSpace(*getTraceID) == "" {
		return "", "", errors.New("--trace-id is required")
	}

	if *getFormat != formatJSON && *getFormat != formatSQL {
		return "", "", fmt.Errorf("--format must be %s or %s", formatJSON, formatSQL)
	}

	if *getOutput != "" && strings.TrimSpace(*getOutput) == "" {
		return "", "", errors.New("--output cannot be blank")
	}

	return *getStore, *getTraceID, nil
}

func runCollector(ctx context.Context, args []string) error {
	source, store, err := parseRunArgs(args)
	if err != nil {
		return err
	}

	db, err := pgx.Connect(ctx, store)
	if err != nil {
		return err
	}

	defer db.Close(context.Background())

	return collector.RunWithIdleTimeout(ctx, source, db, *runIdleTimeout)
}

func getTrace(ctx context.Context, args []string) error {
	store, traceID, err := parseGetArgs(args)
	if err != nil {
		return err
	}

	db, err := pgx.Connect(ctx, store)
	if err != nil {
		return err
	}

	defer db.Close(context.Background())

	var body []byte
	switch *getFormat {
	case formatSQL:
		body, err = collector.Migration(ctx, db, traceID)

	case formatJSON:
		body, err = collector.Get(ctx, db, traceID)
	}

	if err != nil {
		return err
	}

	if *getFormat == formatJSON {
		body = append(body, '\n')
	}

	return writeOutput(*getOutput, body)
}

func writeOutput(path string, body []byte) error {
	if path == "" {
		_, err := os.Stdout.Write(body)

		return err
	}

	file, err := os.CreateTemp(filepath.Dir(path), ".pgrt-*")
	if err != nil {
		return err
	}

	defer os.Remove(file.Name())

	if _, err := file.Write(body); err != nil {
		file.Close()

		return err
	}

	if err := file.Close(); err != nil {
		return err
	}

	return os.Rename(file.Name(), path)
}
