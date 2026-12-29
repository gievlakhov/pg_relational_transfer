package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParseRunArgs(t *testing.T) {
	source, store, err := parseRunArgs([]string{"--source", "src", "--store", "dst"})
	require.NoError(t, err)
	require.Equal(t, "src", source)
	require.Equal(t, "dst", store)
}

func TestParseGetArgs(t *testing.T) {
	tests := []struct {
		flags  []string
		format string
		output string
	}{
		{[]string{"--format=sql", "--output=migration.sql"}, formatSQL, "migration.sql"},
		{[]string{"--format", "sql"}, formatSQL, ""},
		{[]string{"--output=history.json"}, formatJSON, "history.json"},
		{[]string{"--format=json"}, formatJSON, ""},
		{nil, formatJSON, ""},
	}

	for _, tt := range tests {
		args := append([]string{"--store=dst", "--trace-id", "abc"}, tt.flags...)
		store, traceID, err := parseGetArgs(args)
		require.NoError(t, err)
		require.Equal(t, "dst", store)
		require.Equal(t, "abc", traceID)
		require.Equal(t, tt.output, *getOutput)
		require.Equal(t, tt.format, *getFormat)
	}
}

func TestWriteOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "result")
	for _, body := range []string{"BEGIN;\nCOMMIT;\n", "{}\n"} {
		require.NoError(t, writeOutput(path, []byte(body)))

		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, body, string(got))
	}
}

func TestIdleTimeout(t *testing.T) {
	for _, value := range []string{"0", "250ms", "5m", ""} {
		args := []string{"--source", "src", "--store", "dst"}
		want := 30 * time.Second
		if value != "" {
			args = append(args, "--idle-timeout", value)
			want, _ = time.ParseDuration(value)
		}

		_, _, err := parseRunArgs(args)
		require.NoError(t, err)
		require.Equal(t, want, *runIdleTimeout)
	}
}

func TestInvalidArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"missing command", nil, usage},
		{"unknown command", []string{"start"}, usage},
		{"missing source", []string{runCommand, "--store", "dst"}, "--source is required"},
		{"blank source", []string{runCommand, "--source", " ", "--store", "dst"}, "--source is required"},
		{"missing store", []string{runCommand, "--source", "src"}, "--store is required"},
		{"run rejects ID", []string{runCommand, "--source", "src", "--store", "dst", "abc"}, runUsage},
		{"run rejects trace flag", []string{runCommand, "--trace-id", "abc"}, "flag provided but not defined"},
		{"negative timeout", []string{runCommand, "--source", "src", "--store", "dst", "--idle-timeout=-1s"}, "cannot be negative"},
		{"get rejects source", []string{getCommand, "--source", "src", "--store", "dst", "abc"}, "flag provided but not defined"},
		{"empty store", []string{getCommand, "--store=", "abc"}, "--store is required"},
		{"missing ID", []string{getCommand, "--store", "dst"}, "--trace-id is required"},
		{"blank ID", []string{getCommand, "--store", "dst", "--trace-id", " "}, "--trace-id is required"},
		{"positional ID", []string{getCommand, "--store", "dst", "abc"}, getUsage},
		{"unknown format", []string{getCommand, "--store=dst", "--trace-id=abc", "--format=csv"}, "--format must be json or sql"},
		{"blank output", []string{getCommand, "--store=dst", "--trace-id=abc", "--output= "}, "--output cannot be blank"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := run(t.Context(), tt.args)
			require.ErrorContains(t, err, tt.want)
		})
	}
}
