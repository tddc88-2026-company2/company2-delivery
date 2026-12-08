package repository

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

func TestAnomalyComments_Integration_Migration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; PostgreSQL required")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// A connection-local temporary schema isolates concurrent test runs.
	// The transaction pins the connection and rollback removes its tables.
	if _, err := tx.Exec(ctx, `
		CREATE TEMP TABLE anomalies (anomaly_id UUID PRIMARY KEY)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL search_path TO pg_temp"); err != nil {
		t.Fatal(err)
	}

	up, err := migrations.FS.ReadFile("000010_add_anomaly_comments.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(up)); err != nil {
		t.Fatalf("up migration failed: %v", err)
	}

	// Unqualified migration DDL must stay in this connection's temp schema.
	var isolated bool
	if err := tx.QueryRow(ctx, `
		SELECT relpersistence = 't' AND relnamespace = pg_my_temp_schema()
		FROM pg_catalog.pg_class
		WHERE oid = 'anomaly_comments'::regclass
	`).Scan(&isolated); err != nil {
		t.Fatal(err)
	}
	if !isolated {
		t.Fatal("migration created anomaly_comments outside the temporary schema")
	}

	anomalyID := uuid.NewString()
	if _, err := tx.Exec(ctx,
		"INSERT INTO anomalies (anomaly_id) VALUES ($1)", anomalyID,
	); err != nil {
		t.Fatal(err)
	}

	// Valid comments, including the maximum permitted length.
	for _, comment := range []string{"A valid comment", strings.Repeat("x", 2000)} {
		var commentID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO anomaly_comments (anomaly_id, comment_text)
			VALUES ($1, $2)
			RETURNING comment_id::text
		`, anomalyID, comment).Scan(&commentID); err != nil {
			t.Fatalf("valid comment rejected: %v", err)
		}
		if _, err := uuid.Parse(commentID); err != nil {
			t.Fatalf("invalid generated comment UUID: %v", err)
		}
	}

	// Invalid inserts use nested transactions (savepoints), so their
	// expected errors do not abort the surrounding test transaction.
	expectInsertError := func(comment string, id string, expectedCode string) {
		t.Helper()

		nested, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = nested.Rollback(ctx) }()

		_, err = nested.Exec(ctx, `
			INSERT INTO anomaly_comments (anomaly_id, comment_text)
			VALUES ($1, $2)
		`, id, comment)

		var pgErr *pgconn.PgError
		if err == nil {
			t.Fatalf("invalid comment was accepted: %q", comment)
		}
		if !errors.As(err, &pgErr) || pgErr.Code != expectedCode {
			t.Fatalf("expected SQLSTATE %s, got %v", expectedCode, err)
		}
	}

	expectInsertError("", anomalyID, "23514")
	expectInsertError("   ", anomalyID, "23514")
	expectInsertError("\t\t\t", anomalyID, "23514")
	expectInsertError("\n\n", anomalyID, "23514")
	expectInsertError(" \t\r\n ", anomalyID, "23514")
	expectInsertError(strings.Repeat("x", 2001), anomalyID, "23514")
	expectInsertError("Missing anomaly", uuid.NewString(), "23503")

	// Deleting an anomaly must also delete all its comments.
	if _, err := tx.Exec(ctx,
		"DELETE FROM anomalies WHERE anomaly_id = $1", anomalyID,
	); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := tx.QueryRow(ctx,
		"SELECT COUNT(*) FROM anomaly_comments WHERE anomaly_id = $1",
		anomalyID,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("ON DELETE CASCADE failed: %d comments remain", count)
	}

	down, err := migrations.FS.ReadFile("000010_add_anomaly_comments.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down migration failed: %v", err)
	}

	var removed bool
	if err := tx.QueryRow(ctx, `
		SELECT to_regclass('pg_temp.anomaly_comments') IS NULL
	`).Scan(&removed); err != nil {
		t.Fatal(err)
	}
	if !removed {
		t.Fatal("down migration did not remove anomaly_comments")
	}
}
