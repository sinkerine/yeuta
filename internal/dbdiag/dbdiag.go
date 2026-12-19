// Package dbdiag renders database diagnostics without connection credentials.
package dbdiag

import (
	"errors"
	"net/url"
	"strings"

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
