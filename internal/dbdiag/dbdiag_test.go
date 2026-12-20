package dbdiag

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestCauseRedactsInvalidConnectionStrings(t *testing.T) {
	for _, tc := range []struct{ dsn, want string }{
		{"postgres://user:secret-pass@localhost:0/db", "invalid port"},
		{"postgres://user:secret-pass@localhost:65536/db", "invalid port"},
		{"postgres://user:secret-pass@localhost:wrong/db", "invalid port"},
		{"postgres://user:secret-pass@local%ZZhost/db", "invalid percent-encoded token"},
		{"postgres://user:secret-pass%ZZ@localhost/db", "invalid percent-encoded token"},
	} {
		_, err := pgconn.ParseConfig(tc.dsn)
		if err == nil {
			t.Fatalf("test needs an invalid connection string: %q", tc.dsn)
		}
		cause := Cause(err)
		if !strings.Contains(cause, tc.want) || strings.Contains(cause, "secret-pass") || strings.Contains(cause, "postgres://") {
			t.Fatalf("unsafe or unhelpful diagnostic: %q", cause)
		}
	}
}

func TestCauseKeepsRuntimeFailureWithoutPassword(t *testing.T) {
	const password = "secret+pass"
	const dsn = "postgres://user:secret%2Bpass@localhost/db"
	cause := Cause(fmt.Errorf("connection refused: %s, password %s", dsn, password), dsn)
	if !strings.Contains(cause, "connection refused") || strings.Contains(cause, "secret") || strings.Contains(cause, "postgres://") {
		t.Fatalf("unsafe or unhelpful diagnostic: %q", cause)
	}
}
