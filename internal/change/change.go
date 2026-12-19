// Package change provides the shared catalog and job transaction seam for change events.
package change

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
)

const (
	// Channel carries committed ChangeEvent hints, with no replay or event IDs.
	Channel         = "yeuta_changes"
	maxPayloadBytes = 7999
)

// Record queues hints in the transaction that changed their entities. PostgreSQL
// may coalesce identical hints in one transaction; refetching state once suffices.
func Record(ctx context.Context, tx pgx.Tx, event api.ChangeEvent) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if len(raw) <= maxPayloadBytes {
		return notify(ctx, tx, raw)
	}

	part := event
	part.Fields = nil
	// Reserve enough room for any single ID when preflighting the metadata, so
	// an unfit field or client ID is detected before the first NOTIFY.
	maxID := 0
	for _, id := range event.IDs {
		if n := len(strconv.FormatInt(id, 10)); n > maxID {
			maxID = n
		}
	}
	if len(event.IDs) > 0 {
		part.IDs = event.IDs[:0]
	}
	base, err := json.Marshal(part)
	if err != nil {
		return err
	}
	baseBytes := len(base)
	if baseBytes+maxID > maxPayloadBytes {
		return api.Error{Code: api.InvalidArgument, Message: fmt.Sprintf("client_id is too long: the encoded change event with one ID must fit in %d bytes", maxPayloadBytes)}
	}

	fields := event.Fields
	var fieldSizes []int
	if len(fields) > 0 {
		fieldSizes = make([]int, len(fields))
		for i, field := range fields {
			encoded, err := json.Marshal(field)
			if err != nil {
				return err
			}
			fieldSizes[i] = len(encoded)
			if baseBytes+maxID+len(`,"fields":[]`)+fieldSizes[i] > maxPayloadBytes {
				return fmt.Errorf("encoded change event field at index %d cannot fit in %d bytes", i, maxPayloadBytes)
			}
		}
	}

	// Preserve the whole field list whenever it fits with any one ID. If it
	// doesn't, each field group is repeated across the necessary ID chunks.
	for {
		metadataBytes := baseBytes
		fieldEnd := 0
		if len(fields) > 0 {
			metadataBytes += len(`,"fields":[]`)
			for i, size := range fieldSizes {
				if i > 0 {
					size++
				} // comma
				if metadataBytes+size+maxID > maxPayloadBytes {
					break
				}
				metadataBytes += size
				fieldEnd++
			}
		}
		part.Fields = fields[:fieldEnd]
		if err := notifyIDs(ctx, tx, part, event.IDs, metadataBytes); err != nil {
			return err
		}
		fields = fields[fieldEnd:]
		fieldSizes = fieldSizes[fieldEnd:]
		if len(fields) == 0 {
			return nil
		}
	}
}

func notifyIDs(ctx context.Context, tx pgx.Tx, part api.ChangeEvent, ids []int64, metadataBytes int) error {
	for {
		size := metadataBytes
		end := 0
		for i, id := range ids {
			n := len(strconv.FormatInt(id, 10))
			if i > 0 {
				n++
			} // comma
			if size+n > maxPayloadBytes {
				break
			}
			size += n
			end++
		}
		part.IDs = ids[:end]
		raw, err := json.Marshal(part)
		if err != nil {
			return err
		}
		if err := notify(ctx, tx, raw); err != nil {
			return err
		}
		ids = ids[end:]
		if len(ids) == 0 {
			return nil
		}
	}
}

func notify(ctx context.Context, tx pgx.Tx, payload []byte) error {
	_, err := tx.Exec(ctx, "SELECT pg_notify($1, $2)", Channel, string(payload))
	return err
}
