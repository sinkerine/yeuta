// Package change provides the shared catalog and job transaction seam for change events.
package change

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
)

// Record receives an event in the transaction that changed its entities.
// It is a no-op until T023 implements notification.
func Record(_ context.Context, _ pgx.Tx, _ api.ChangeEvent) error { return nil }
