package testdb_test

import (
	"context"
	"net"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestOpenIsolatedAndCleanedUp(t *testing.T) {
	dsn := make(chan string, 2)
	t.Run("clusters", func(t *testing.T) {
		for _, name := range []string{"first", "second"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				url := testdb.Open(t)
				dsn <- url
				conn, err := pgx.Connect(t.Context(), url)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := conn.Close(context.Background()); err != nil {
						t.Error(err)
					}
				})
				var version int
				if err := conn.QueryRow(t.Context(), `SELECT current_setting('server_version_num')::int`).Scan(&version); err != nil || version/10000 != 18 {
					t.Fatalf("server_version_num=%d: %v", version, err)
				}
				if _, err := conn.Exec(t.Context(), `CREATE TABLE isolation_probe (id int)`); err != nil {
					t.Fatal(err)
				}
			})
		}
	})
	close(dsn)
	seen := map[string]bool{}
	for url := range dsn {
		cfg, err := pgx.ParseConfig(url)
		if err != nil {
			t.Fatal(err)
		}
		address := net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port)))
		if seen[address] {
			t.Fatal("clusters share a DSN")
		}
		seen[address] = true
		conn, err := pgx.Connect(t.Context(), url)
		if err == nil {
			_ = conn.Close(context.Background())
			t.Error("cluster still accepting connections after cleanup")
		}
	}
	if len(seen) != 2 {
		t.Errorf("got %d clusters, want 2", len(seen))
	}
}
