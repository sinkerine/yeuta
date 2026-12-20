// Package dbdiag renders database diagnostics without connection credentials.
package dbdiag

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
)

// Cause returns text, rather than wrapping a driver error that may retain the
// original connection string in an exported field.
func Cause(err error, connectionStrings ...string) string {
	var secrets []string
	var parseErr *pgconn.ParseConfigError
	if errors.As(err, &parseErr) {
		// The driver's rendered parse error embeds the connection string.
		// Report only fixed diagnostics when parsing did not produce a safe cause.
		var urlErr *url.Error
		if errors.As(parseErr.Unwrap(), &urlErr) {
			return "malformed PostgreSQL connection URL"
		}
		if strings.HasSuffix(parseErr.Error(), "`: invalid port") {
			return "invalid port in PostgreSQL connection configuration"
		}
		if strings.Contains(parseErr.Error(), "invalid percent-encoded token") {
			return "invalid percent-encoded token in PostgreSQL connection configuration"
		}
		return "invalid PostgreSQL connection parameter"
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		secrets = append(secrets, connectErr.Config.Password)
	}
	for _, dsn := range connectionStrings {
		if dsn == "" {
			continue
		}
		if cfg, parse := pgconn.ParseConfig(dsn); parse == nil {
			secrets = append(secrets, cfg.Password)
		}
		if u, parse := url.Parse(dsn); parse == nil && u.User != nil {
			if pw, ok := u.User.Password(); ok {
				secrets = append(secrets, pw)
			}
		}
	}
	cause := err.Error()
	for _, dsn := range connectionStrings {
		if dsn != "" {
			cause = strings.ReplaceAll(cause, dsn, "[redacted]")
		}
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		for _, form := range []string{secret, url.QueryEscape(secret), url.PathEscape(secret)} {
			cause = strings.ReplaceAll(cause, form, "[redacted]")
		}
	}
	return cause
}

// SafeCause diagnoses request failures without formatting error strings that
// may contain SQL parameters, paths, or connection credentials.
func SafeCause(err error) string {
	var server *pgconn.PgError
	var parse *pgconn.ParseConfigError
	var connect *pgconn.ConnectError
	var errno syscall.Errno
	switch {
	case errors.As(err, &server):
		if len(server.Code) == 5 && strings.Trim(server.Code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") == "" {
			return "PostgreSQL SQLSTATE " + server.Code
		}
		return "PostgreSQL server error"
	case errors.As(err, &parse):
		return Cause(parse)
	case errors.As(err, &connect):
		return "PostgreSQL connection failed"
	case errors.As(err, &errno):
		return errno.Error()
	default:
		return fmt.Sprintf("unexpected cause (%T)", err)
	}
}
