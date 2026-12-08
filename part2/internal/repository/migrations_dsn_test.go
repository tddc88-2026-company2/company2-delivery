package repository

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

// A keyword/value DSN, which the pgx pool accepts, also works for the
// migrations. They used to append "?sslmode=disable" to it, which made the
// database name "axis_analytics?sslmode=disable".
func TestNewPostgresRepository_KeywordValueDSN(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping postgres integration test: DATABASE_URL not set")
	}
	cfg, err := pgconn.ParseConfig(dbURL)
	if err != nil {
		t.Fatalf("parse DATABASE_URL: %v", err)
	}
	quote := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace
	dsn := fmt.Sprintf("host=%s port=%d user='%s' password='%s' dbname='%s'",
		cfg.Host, cfg.Port, quote(cfg.User), quote(cfg.Password), quote(cfg.Database))

	repo, err := NewPostgresRepository(context.Background(), dsn, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository with a keyword/value DSN: %v", err)
	}
	repo.Close()
}

// Without sslmode in the DSN, the migrations ask the server for TLS
// first, as the pool does (pgx's default is prefer), so they work with a
// PostgreSQL that only accepts TLS. They used to force sslmode=disable.
func TestNewPostgresRepository_MigrationsAskForTLSLikeThePool(t *testing.T) {
	t.Setenv("PGSSLMODE", "") // pgx would read it as the default sslmode
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	firstMessage := make(chan []byte, 1)
	go func() {
		conn, err := ln.Accept()
		_ = ln.Close() // so a retry without TLS is refused at once
		if err != nil {
			firstMessage <- nil
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 8)
		if _, err := io.ReadFull(conn, buf); err != nil {
			buf = nil
		}
		firstMessage <- buf
	}()

	dsn := "postgres://axis_user:secret@" + ln.Addr().String() + "/axis_analytics?connect_timeout=5"
	if _, err := NewPostgresRepository(context.Background(), dsn, zap.NewNop()); err == nil {
		t.Fatal("NewPostgresRepository succeeded against a server that closes every connection")
	}

	sslRequest := []byte{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x2f} // length 8, request code 80877103
	if got := <-firstMessage; !bytes.Equal(got, sslRequest) {
		t.Fatalf("first message from the migrations = %x, want an SSLRequest %x", got, sslRequest)
	}
}
