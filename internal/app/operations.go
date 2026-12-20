package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/change"
	"github.com/sinkerine/yeuta/internal/dbdiag"
	"github.com/sinkerine/yeuta/internal/equipment"
)

const operationChunkSize = 200

// OperationFields maps independent fields (or individual membership keys) to
// their JSON values. A store must read every requested key, including absent
// memberships, and write only the supplied keys.
type OperationFields map[string]json.RawMessage

type OperationEdit struct {
	PhotoID int64
	Fields  OperationFields
}

type OperationFieldStore interface {
	ReadFields(context.Context, pgx.Tx, int64, []string) (OperationFields, error)
	WriteFields(context.Context, pgx.Tx, int64, OperationFields) error
}

func operationConflict(message string) error { return api.Error{Code: api.Conflict, Message: message} }

func changeUUID(req api.WriteRequest) (id pgtype.UUID, err error) {
	if err = req.ValidateClientID(); err != nil {
		return
	}
	if strings.ContainsRune(req.ClientName, 0) {
		return id, invalid("client_name must not contain NUL")
	}
	if req.ChangeID != "" && id.Scan(req.ChangeID) != nil {
		err = invalid("change_id must be a UUID")
	}
	return
}

// changeRequest omits the UUID (the lookup key). Store its encoding as a
// string so JSONB cannot collapse distinct inputs such as 2 and 2.0. Operation
// edits are normalized to photo ID order before encoding.
func changeRequest(scope string, req api.WriteRequest, body any) ([]byte, error) {
	req.ChangeID = ""
	return json.Marshal(struct {
		Scope   string
		Request api.WriteRequest
		Body    any
	}{scope, req, body})
}

func replayChange[T any](ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id pgtype.UUID, request []byte, result *T) (bool, error) {
	if !id.Valid {
		return false, nil
	}
	var raw []byte
	var match bool
	err := db.QueryRow(ctx, `SELECT result,request=$2 FROM applied_changes WHERE change_id=$1`, id, string(request)).Scan(&raw, &match)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !match {
		return false, operationConflict("change_id already belongs to a different request")
	}
	return true, json.Unmarshal(raw, result)
}

func saveChange(ctx context.Context, tx pgx.Tx, id pgtype.UUID, request []byte, result any) error {
	if !id.Valid {
		return nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	cmd, err := tx.Exec(ctx, `INSERT INTO applied_changes(change_id,computer_id,request,result)
 SELECT $1,id,$2,$3::jsonb FROM computers WHERE kind='server'
 ON CONFLICT (change_id) DO UPDATE SET result=excluded.result`, id, string(request), raw)
	if err == nil && cmd.RowsAffected() != 1 {
		return errors.New("server computer missing for applied change")
	}
	return err
}

// applyChange serializes replay by UUID and stores successful results in the
// same transaction as the mutation. The caller owns any in-memory publication.
// Callers with parameters beyond WriteRequest pass the full request as body.
func applyChange[T any](ctx context.Context, pool *pgxpool.Pool, req api.WriteRequest, apply func(pgx.Tx) (T, error), body ...any) (result T, err error) {
	if err := req.ValidateWrite(); err != nil {
		return result, err
	}
	id, err := changeUUID(req)
	if err != nil {
		return result, err
	}
	request, err := changeRequest(fmt.Sprintf("%T", result), req, body)
	if err != nil {
		return result, err
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if id.Valid {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::uuid::text, 52937))`, id); err != nil {
				return err
			}
			if found, err := replayChange(ctx, tx, id, request, &result); found || err != nil {
				return err
			}
		}
		result, err = apply(tx)
		if err != nil {
			return err
		}
		return saveChange(ctx, tx, id, request, result)
	})
	return
}

// Hold request and operation locks across chunks, without an open transaction.
// Legacy single-transaction writers use the same change-ID lock. Operation
// locks use PostgreSQL's separate two-int key space; always acquire them second.
func (l *Library) operationConnection(ctx context.Context, id pgtype.UUID, run func(*pgxpool.Conn) error) error {
	conn, err := l.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(cleanup, `SELECT pg_advisory_unlock_all()`); err != nil {
			_ = conn.Hijack().Close(cleanup)
			return
		}
		conn.Release()
	}()
	if id.Valid {
		if _, err = conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1::uuid::text,52937))`, id); err != nil {
			return err
		}
	}
	return run(conn)
}

func lockOperation(ctx context.Context, conn *pgxpool.Conn, id int64) error {
	_, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1::int,$2::int)`, int32(id>>32), int32(id))
	return err
}

func lookupOperation(ctx context.Context, conn *pgxpool.Conn, id int64) (op api.Operation, err error) {
	op.ID = id
	err = conn.QueryRow(ctx, `SELECT type,source,coalesce(client_id,''),coalesce(client_name,''),state FROM operations WHERE id=$1`, id).Scan(&op.Type, &op.Source, &op.ClientID, &op.ClientName, &op.State)
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound("operation not found")
	}
	return
}

func pendingOperationResult(id int64, ids []int64) api.BatchResult {
	result := api.BatchResult{OperationID: id, Failed: len(ids), Items: make([]api.BatchItem, len(ids))}
	for i, id := range ids {
		result.Items[i] = api.BatchItem{PhotoID: id, Status: "failed", Reason: "transaction not committed"}
	}
	return result
}

func setOperationChunk(r *api.BatchResult, offset int, items []api.BatchItem) {
	copy(r.Items[offset:], items)
	for _, item := range items {
		switch item.Status {
		case "applied":
			r.Applied++
			r.Failed--
		case "skipped":
			r.Skipped++
			r.Failed--
		}
	}
}

// RecordOperation begins or extends a photo batch. Only committed chunks are
// undoable. If a later chunk fails, the returned (and replayed) result lists
// every uncommitted photo as failed. Use a new change ID to retry those photos.
func (l *Library) RecordOperation(ctx context.Context, req api.WriteRequest, source, operationType string, edits []OperationEdit, store OperationFieldStore) (result api.BatchResult, err error) {
	id, err := changeUUID(req)
	if err != nil {
		return result, err
	}
	if err := validateOperationSource(req, source); err != nil {
		return result, err
	}
	if operationType == "" || store == nil || len(edits) == 0 {
		return result, invalid("operation type, fields store and photos are required")
	}
	if len(edits) > api.MaxExplicitTargetPhotos {
		return result, api.Error{Code: api.TooMany, Message: fmt.Sprintf("at most %d photos per request", api.MaxExplicitTargetPhotos)}
	}
	edits = slices.Clone(edits)
	slices.SortFunc(edits, func(a, b OperationEdit) int {
		if a.PhotoID < b.PhotoID {
			return -1
		}
		if a.PhotoID > b.PhotoID {
			return 1
		}
		return 0
	})
	ids := make([]int64, len(edits))
	for i, edit := range edits {
		if edit.PhotoID <= 0 || len(edit.Fields) == 0 || i > 0 && edit.PhotoID == ids[i-1] {
			return result, invalid("each photo must have a unique positive ID and at least one field")
		}
		ids[i] = edit.PhotoID
	}
	request, err := changeRequest("record_operation", req, struct {
		Source, Type string
		Edits        []OperationEdit
	}{source, operationType, edits})
	if err != nil {
		return result, err
	}
	err = l.operationConnection(ctx, id, func(conn *pgxpool.Conn) error {
		if found, err := replayChange(ctx, conn, id, request, &result); found || err != nil {
			return err
		}
		opID, err := prepareOperation(ctx, conn, req, source, operationType)
		if err != nil {
			return err
		}
		begin := req.OperationID == nil
		result = pendingOperationResult(opID, ids)
		return commitOperationChunks(ctx, conn, func(ctx context.Context, tx pgx.Tx, result api.BatchResult) error {
			return saveChange(ctx, tx, id, request, result)
		}, &result, func(tx pgx.Tx, offset, end int) ([]api.BatchItem, error) {
			if begin && offset == 0 {
				if err := insertOperation(ctx, tx, opID, operationType, source, req); err != nil {
					return nil, err
				}
			}
			return editOperationChunk(ctx, tx, opID, operationEventClient(req, source), edits[offset:end], store)
		})
	})
	return
}

func validateOperationSource(req api.WriteRequest, source string) error {
	switch source {
	case "system":
		if err := req.ValidateClientID(); err != nil {
			return err
		}
		if strings.ContainsRune(req.ClientName, 0) {
			return invalid("client_name must not contain NUL")
		}
	case "web", "desktop":
		if err := req.ValidateWrite(); err != nil {
			return err
		}
		if req.ClientID == "" {
			return invalid("client_id is required for UI operations")
		}
	case "mcp":
		if err := req.ValidateWrite(); err != nil {
			return err
		}
	default:
		return invalid("invalid operation source")
	}
	return nil
}

func ownsOperation(req api.WriteRequest, source string, op api.Operation) bool {
	if source == "mcp" {
		return op.Source == "mcp" && op.ClientName == req.ClientName
	}
	return source == op.Source && op.ClientID == req.ClientID
}

func operationEventClient(req api.WriteRequest, source string) string {
	if source == "mcp" {
		return ""
	}
	return req.ClientID
}

func canReverseOperation(req api.WriteRequest, source string, op api.Operation) bool {
	if op.Source == "system" || ownsOperation(req, source, op) {
		return true
	}
	if source != "web" && source != "desktop" {
		return false
	}
	return op.Source == "mcp" || (op.Source == "web" || op.Source == "desktop") && op.ClientID == req.ClientID
}

func prepareOperation(ctx context.Context, conn *pgxpool.Conn, req api.WriteRequest, source, operationType string) (int64, error) {
	var id int64
	if req.OperationID == nil {
		if err := conn.QueryRow(ctx, `SELECT nextval(pg_get_serial_sequence('operations','id'))`).Scan(&id); err != nil {
			return 0, err
		}
		return id, lockOperation(ctx, conn, id)
	}
	id = *req.OperationID
	if err := lockOperation(ctx, conn, id); err != nil {
		return 0, err
	}
	op, err := lookupOperation(ctx, conn, id)
	if err != nil {
		return 0, err
	}
	if op.State != "applied" || op.Type != operationType || !ownsOperation(req, source, op) {
		return 0, operationConflict("operation cannot be continued by this request")
	}
	return id, checkOperationJob(ctx, conn, id)
}

func insertOperation(ctx context.Context, tx pgx.Tx, id int64, kind, source string, req api.WriteRequest) error {
	clientID := operationEventClient(req, source)
	_, err := tx.Exec(ctx, `INSERT INTO operations(id,type,source,client_id,client_name) VALUES($1,$2,$3,$4,$5)`, id, kind, source, clientID, req.ClientName)
	return err
}

func commitOperationChunks(ctx context.Context, conn *pgxpool.Conn, save func(context.Context, pgx.Tx, api.BatchResult) error, result *api.BatchResult, apply func(pgx.Tx, int, int) ([]api.BatchItem, error)) error {
	for offset := 0; offset == 0 || offset < len(result.Items); offset += operationChunkSize {
		end := min(offset+operationChunkSize, len(result.Items))
		next := *result
		next.Items = slices.Clone(result.Items)
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			items, err := apply(tx, offset, end)
			if err != nil {
				return err
			}
			setOperationChunk(&next, offset, items)
			return save(ctx, tx, next)
		})
		if err != nil {
			if offset == 0 {
				*result = api.BatchResult{}
				return err
			}
			slog.Error("operation chunk did not commit", "operation_id", result.OperationID, "offset", offset, "error", dbdiag.Cause(err))
			for i := offset; i < len(result.Items); i++ {
				result.Items[i].Reason = "not applied: an earlier chunk could not be committed"
				if i < end {
					result.Items[i].Reason = "the photo's transaction could not be committed"
				}
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := pgx.BeginFunc(cleanup, conn, func(tx pgx.Tx) error { return save(cleanup, tx, *result) }); err != nil {
				slog.Error("could not persist operation failure reasons", "operation_id", result.OperationID, "error", dbdiag.Cause(err))
				for i := offset; i < len(result.Items); i++ {
					result.Items[i].Reason = "transaction not committed"
				}
			}
			return nil
		}
		*result = next
	}
	return nil
}

func lockOperationPhotos(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]bool, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM photos WHERE id=ANY($1) ORDER BY id FOR NO KEY UPDATE`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := make(map[int64]bool, len(ids))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		found[id] = true
	}
	return found, rows.Err()
}

func differentOperationFields(actual, expected OperationFields) ([]string, error) {
	keys := slices.Sorted(maps.Keys(expected))
	var different []string
	for _, key := range keys {
		var a, b any
		// UseNumber preserves large integer values such as membership IDs.
		read := func(raw json.RawMessage, value *any) error {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			return dec.Decode(value)
		}
		if err := read(actual[key], &a); err != nil {
			return nil, fmt.Errorf("read current operation field %q: %w", key, err)
		}
		if err := read(expected[key], &b); err != nil {
			return nil, fmt.Errorf("read expected operation field %q: %w", key, err)
		}
		if !reflect.DeepEqual(a, b) {
			different = append(different, key)
		}
	}
	return different, nil
}

func editOperationChunk(ctx context.Context, tx pgx.Tx, opID int64, clientID string, edits []OperationEdit, store OperationFieldStore) ([]api.BatchItem, error) {
	if fields, ok := store.(PhotoOperationFields); ok {
		return editPhotoOperationChunk(ctx, tx, opID, clientID, edits, fields)
	}
	ids := make([]int64, len(edits))
	for i, edit := range edits {
		ids[i] = edit.PhotoID
	}
	found, err := lockOperationPhotos(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]api.BatchItem, 0, len(edits))
	for _, edit := range edits {
		item := api.BatchItem{PhotoID: edit.PhotoID, Status: "applied"}
		if !found[edit.PhotoID] {
			item.Status = "failed"
			item.Reason = "photo not found"
		} else {
			// A domain error affects one photo; unexpected DB failures roll back the chunk.
			err := pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
				current, err := store.ReadFields(ctx, savepoint, edit.PhotoID, slices.Sorted(maps.Keys(edit.Fields)))
				if err != nil {
					return err
				}
				touched, err := differentOperationFields(current, edit.Fields)
				if err != nil {
					return err
				}
				if len(touched) == 0 {
					item.Status = "skipped"
					item.Reason = "no change"
					return nil
				}
				var before, after OperationFields
				err = savepoint.QueryRow(ctx, `SELECT before,after FROM operation_items WHERE operation_id=$1 AND photo_id=$2`, opID, edit.PhotoID).Scan(&before, &after)
				if errors.Is(err, pgx.ErrNoRows) {
					before, after = make(OperationFields), make(OperationFields)
				} else if err != nil {
					return err
				}
				fields := make(OperationFields, len(touched))
				for _, key := range touched {
					if old, ok := after[key]; ok {
						conflict, err := differentOperationFields(current, OperationFields{key: old})
						if err != nil {
							return err
						}
						if len(conflict) > 0 {
							item.Status = "skipped"
							item.Reason = "changed elsewhere: " + key
							return nil
						}
					} else {
						before[key] = current[key]
					}
					after[key] = edit.Fields[key]
					fields[key] = edit.Fields[key]
				}
				if err := writeOperationFields(ctx, savepoint, store, edit.PhotoID, clientID, fields); err != nil {
					return err
				}
				_, err = savepoint.Exec(ctx, `INSERT INTO operation_items(operation_id,photo_id,before,after,result) VALUES($1,$2,$3,$4,'applied')
     ON CONFLICT(operation_id,photo_id) DO UPDATE SET before=excluded.before,after=excluded.after,result='applied',reason=NULL`, opID, edit.PhotoID, before, after)
				return err
			})
			if err != nil {
				var domain api.Error
				if !errors.As(err, &domain) {
					return nil, err
				}
				item.Status = "failed"
				item.Reason = domain.Message
			}
		}
		items = append(items, item)
	}
	return items, nil
}

func writeOperationFields(ctx context.Context, tx pgx.Tx, store OperationFieldStore, id int64, clientID string, fields OperationFields) error {
	if err := store.WriteFields(ctx, tx, id, fields); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE photos SET revision=revision+1 WHERE id=$1`, id); err != nil {
		return err
	}
	keys := make(map[string]bool, len(fields))
	for key := range fields {
		if strings.HasPrefix(key, "tag:") {
			key = "tags"
		}
		keys[key] = true
	}
	return change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangePhoto, IDs: []int64{id}, Fields: slices.Sorted(maps.Keys(keys)), ClientID: clientID})
}

// UndoOperation reverses the operation, or redoes only photos that were undone.
// A partially committed transition can be reversed; each item's last committed
// state determines eligibility. The resolver supplies the store for its type.
func (l *Library) UndoOperation(ctx context.Context, req api.WriteRequest, source string, opID int64, redo bool, resolve func(string) OperationFieldStore) (result api.BatchResult, err error) {
	id, err := changeUUID(req)
	if err != nil {
		return result, err
	}
	if err := validateOperationSource(req, source); err != nil {
		return result, err
	}
	if opID <= 0 || resolve == nil || req.OperationID != nil {
		return result, invalid("undo requires an operation ID and field store resolver")
	}
	request, err := changeRequest("undo_operation", req, struct {
		ID     int64
		Redo   bool
		Source string
	}{opID, redo, source})
	if err != nil {
		return result, err
	}
	from, to := "applied", "undone"
	if redo {
		from, to = to, from
	}
	// Use the same profile gate before operation and photo locks as set_lens_profile.
	lensStore, release := l.acquireOperationStore(setLensProfileOperation)
	defer release()
	err = l.operationConnection(ctx, id, func(conn *pgxpool.Conn) error {
		if found, err := replayChange(ctx, conn, id, request, &result); found || err != nil {
			return err
		}
		if err := lockOperation(ctx, conn, opID); err != nil {
			return err
		}
		op, err := lookupOperation(ctx, conn, opID)
		if err != nil {
			return err
		}
		if !canReverseOperation(req, source, op) {
			return operationConflict("operation belongs to another client")
		}
		if err := checkOperationJob(ctx, conn, opID); err != nil {
			return err
		}
		if op.State != from {
			return operationConflict("operation is already " + op.State)
		}
		var collectionID int64
		if op.Type == collectionOperation {
			if err := conn.QueryRow(ctx, `SELECT collection_id FROM operations WHERE id=$1`, opID).Scan(&collectionID); err != nil {
				return err
			}
		}
		store := resolve(op.Type)
		if op.Type == setLensProfileOperation {
			if _, ok := store.(PhotoOperationFields); ok {
				store = lensStore
			}
		}
		if store == nil && collectionID == 0 {
			return operationConflict("operation type cannot be undone")
		}
		rows, err := conn.Query(ctx, `SELECT photo_id FROM operation_items WHERE operation_id=$1 AND result=$2 ORDER BY photo_id`, opID, from)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		result = pendingOperationResult(opID, ids)
		return commitOperationChunks(ctx, conn, func(ctx context.Context, tx pgx.Tx, result api.BatchResult) error {
			return saveChange(ctx, tx, id, request, result)
		}, &result, func(tx pgx.Tx, offset, end int) ([]api.BatchItem, error) {
			if offset == 0 {
				if _, err := tx.Exec(ctx, `UPDATE operations SET state=$2 WHERE id=$1`, opID, to); err != nil {
					return nil, err
				}
			}
			if collectionID != 0 {
				return collectionChunk(ctx, tx, opID, collectionID, operationEventClient(req, source), ids[offset:end], false, from, to)
			}
			return reverseOperationChunk(ctx, tx, opID, from, to, operationEventClient(req, source), ids[offset:end], store)
		})
	})
	return
}

func reverseOperationChunk(ctx context.Context, tx pgx.Tx, opID int64, from, to, clientID string, ids []int64, store OperationFieldStore) ([]api.BatchItem, error) {
	if fields, ok := store.(PhotoOperationFields); ok {
		return reversePhotoOperationChunk(ctx, tx, opID, from, to, clientID, ids, fields)
	}
	found, err := lockOperationPhotos(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]api.BatchItem, 0, len(ids))
	for _, id := range ids {
		item := api.BatchItem{PhotoID: id, Status: "applied"}
		state := to
		if !found[id] {
			item.Status = "skipped"
			item.Reason = "photo not found"
		} else {
			err := pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
				var before, after OperationFields
				if err := savepoint.QueryRow(ctx, `SELECT before,after FROM operation_items WHERE operation_id=$1 AND photo_id=$2`, opID, id).Scan(&before, &after); err != nil {
					return err
				}
				if from == "undone" {
					before, after = after, before
				}
				current, err := store.ReadFields(ctx, savepoint, id, slices.Sorted(maps.Keys(after)))
				if err != nil {
					return err
				}
				changed, err := differentOperationFields(current, after)
				if err != nil {
					return err
				}
				if len(changed) > 0 {
					item.Status = "skipped"
					item.Reason = "changed elsewhere: " + strings.Join(changed, ", ")
					return nil
				}
				return writeOperationFields(ctx, savepoint, store, id, clientID, before)
			})
			if err != nil {
				var domain api.Error
				if !errors.As(err, &domain) {
					return nil, err
				}
				item.Status = "skipped"
				item.Reason = domain.Message
			}
		}
		if item.Status != "applied" {
			state = from
		}
		if _, err := tx.Exec(ctx, `UPDATE operation_items SET result=$3,reason=nullif($4,'') WHERE operation_id=$1 AND photo_id=$2`, opID, id, state, item.Reason); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// ListOperations returns newest IDs first, using beforeID=0 for the first page.
func (l *Library) ListOperations(ctx context.Context, beforeID int64, limit int) ([]api.Operation, error) {
	if beforeID < 0 || limit < 1 || limit > api.MaxOperationPageSize {
		return nil, invalid(fmt.Sprintf("invalid operation cursor or limit (1–%d)", api.MaxOperationPageSize))
	}
	rows, err := l.pool.Query(ctx, `SELECT id,type,source,coalesce(client_id,'') AS client_id,coalesce(client_name,'') AS client_name,state,created_at,
 (SELECT count(*) FROM operation_items WHERE operation_id=operations.id)
 FROM operations WHERE ($1::bigint=0 OR id<$1::bigint) ORDER BY id DESC LIMIT $2`, beforeID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[api.Operation])
}

// PhotoOperationFields implements the rating, flag, color_label, and per-tag
// membership keys ("tag:<positive id>") for use by photo-editing callers.
type PhotoOperationFields struct{ profiles *equipment.Profiles }

func operationTagID(key string) (int64, error) {
	text, ok := strings.CutPrefix(key, "tag:")
	if !ok {
		return 0, invalid("unsupported operation field: " + key)
	}
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != text {
		return 0, invalid("invalid tag membership key: " + key)
	}
	return id, nil
}

func (PhotoOperationFields) ReadFields(ctx context.Context, tx pgx.Tx, id int64, keys []string) (OperationFields, error) {
	var rating int
	var flag, color string
	if err := tx.QueryRow(ctx, `SELECT rating,flag,color_label FROM photos WHERE id=$1`, id).Scan(&rating, &flag, &color); err != nil {
		return nil, err
	}
	values := make(OperationFields, len(keys))
	for _, key := range keys {
		var value any
		switch key {
		case "rating":
			value = rating
		case "flag":
			value = flag
		case "color_label":
			value = color
		default:
			tag, err := operationTagID(key)
			if err != nil {
				return nil, err
			}
			var present bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM photo_tags WHERE photo_id=$1 AND tag_id=$2)`, id, tag).Scan(&present); err != nil {
				return nil, err
			}
			value = present
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		values[key] = raw
	}
	return values, nil
}

func (PhotoOperationFields) WriteFields(ctx context.Context, tx pgx.Tx, id int64, values OperationFields) error {
	for _, key := range slices.Sorted(maps.Keys(values)) {
		raw := values[key]
		switch key {
		case "rating":
			var value *int
			if json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 || *value > 5 {
				return invalid("rating must be an integer from 0 to 5")
			}
			if _, err := tx.Exec(ctx, `UPDATE photos SET rating=$2 WHERE id=$1`, id, *value); err != nil {
				return err
			}
		case "flag", "color_label":
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return invalid("invalid " + key)
			}
			allowed := []string{"none", "pick", "reject"}
			query := `UPDATE photos SET flag=$2 WHERE id=$1`
			if key == "color_label" {
				allowed = []string{"none", "red", "yellow", "green", "blue", "purple"}
				query = `UPDATE photos SET color_label=$2 WHERE id=$1`
			}
			if !slices.Contains(allowed, value) {
				return invalid("invalid " + key)
			}
			if _, err := tx.Exec(ctx, query, id, value); err != nil {
				return err
			}
		default:
			tag, err := operationTagID(key)
			if err != nil {
				return err
			}
			var present *bool
			if json.Unmarshal(raw, &present) != nil || present == nil {
				return invalid("tag membership must be a boolean")
			}
			if *present {
				var tagID int64
				err := tx.QueryRow(ctx, `SELECT id FROM tags WHERE id=$1 FOR KEY SHARE`, tag).Scan(&tagID)
				if errors.Is(err, pgx.ErrNoRows) {
					return notFound("tag not found")
				}
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO photo_tags(photo_id,tag_id) VALUES($1,$2)`, id, tagID); err != nil {
					return err
				}
			} else if _, err := tx.Exec(ctx, `DELETE FROM photo_tags WHERE photo_id=$1 AND tag_id=$2`, id, tag); err != nil {
				return err
			}
		}
	}
	return nil
}
