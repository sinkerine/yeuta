package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/jobs"
)

// ResolveTarget freezes the accepted IDs in the caller's transaction. Use a
// repeatable-read transaction if resolving a folder alongside other reads.
func (l *Library) ResolveTarget(ctx context.Context, tx pgx.Tx, target api.Target) ([]int64, error) {
	if err := validateTargetShape(target); err != nil {
		return nil, err
	}
	if target.Folder == nil {
		if target.Filter != nil || target.MaxPhotos != nil {
			return nil, invalid("filter and max_photos require a folder target")
		}
		if len(target.PhotoIDs) == 0 {
			return nil, invalid("photo_ids must not be empty")
		}
		if len(target.PhotoIDs) > api.MaxExplicitTargetPhotos {
			return nil, tooManyTarget(api.MaxExplicitTargetPhotos, len(target.PhotoIDs))
		}
		ids := slices.Clone(target.PhotoIDs)
		slices.Sort(ids)
		for i, id := range ids {
			if id <= 0 || i > 0 && id == ids[i-1] {
				return nil, invalid("photo_ids must contain unique positive IDs")
			}
		}
		return ids, nil
	}
	folder, err := normalizeFolder(*target.Folder)
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(folder.Path, "*?[]") || strings.ContainsAny(folder.Root, "*?[]") {
		return nil, invalid("folder target must not contain wildcards")
	}
	// A cataloged folder may be missing, but an existing path must still be
	// confined to its configured server root (including symlink resolution).
	if dir, local := l.roots[folder.Root]; local {
		if err := checkTargetFolder(dir, folder.Path); err != nil {
			return nil, err
		}
	}
	limit := api.DefaultFolderTargetPhotos
	if target.MaxPhotos != nil {
		limit = *target.MaxPhotos
	}
	if limit < api.MinFolderTargetPhotos || limit > api.MaxFolderTargetPhotos {
		return nil, invalid("max_photos must be between 1 and 10000")
	}
	filter := api.Filter{Version: api.FilterVersion}
	if target.Filter != nil {
		filter = *target.Filter
		if filter.Source != nil {
			return nil, invalid("target.filter must not specify source")
		}
	}
	// Folder paths are catalog paths, including known empty watched folders.
	var found bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM library_roots r WHERE r.name=$1 AND ($2='.' OR
  EXISTS(SELECT 1 FROM watched_folders w WHERE w.root_id=r.id AND w.rel_path=$2) OR
  EXISTS(SELECT 1 FROM photo_files f WHERE f.root_id=r.id AND starts_with(f.rel_path,$2||'/'))))`, folder.Root, folder.Path).Scan(&found)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, notFound("library folder not found")
	}
	filter.Source = &api.FilterSource{Folder: &folder}
	ids, err := catalog.FilterPhotoIDs(ctx, tx, filter, nil)
	if err != nil {
		return nil, err
	}
	if len(ids) > limit {
		return nil, tooManyTarget(limit, len(ids))
	}
	slices.Sort(ids)
	return ids, nil
}

func checkTargetFolder(dir, path string) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} // Offline roots still have catalog metadata.
	if err != nil {
		return api.Error{Code: api.Unavailable, Message: "library root is not accessible"}
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return invalid("target folder must be a directory inside the library root")
	}
	return nil
}

func validateTargetShape(target api.Target) error {
	if (target.PhotoIDs == nil) == (target.Folder == nil) {
		return invalid("target requires exactly one of photo_ids and folder")
	}
	return nil
}

func tooManyTarget(limit, count int) error {
	return api.Error{Code: api.TooMany, Message: fmt.Sprintf("target exceeds the limit of %d photos", limit), Details: map[string]int{"count": count}}
}

// PreviewTarget returns a single ID page and the first names from the same
// snapshot. It does not reserve a job, journal entry, or change ID.
func (l *Library) PreviewTarget(ctx context.Context, target api.Target, offset int) (preview api.TargetPreview, err error) {
	if offset < 0 {
		return preview, invalid("preview offset must not be negative")
	}
	err = pgx.BeginTxFunc(ctx, l.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		ids, err := l.ResolveTarget(ctx, tx, target)
		if err != nil {
			return err
		}
		preview.Count = len(ids)
		offset = min(offset, len(ids))
		preview.PhotoIDs = append([]int64{}, ids[offset:min(offset+api.JobResultPageSize, len(ids))]...)
		root, path, recursive := "", ".", false
		if target.Folder != nil {
			f, _ := normalizeFolder(*target.Folder)
			root, path, recursive = f.Root, f.Path, f.Recursive
		}
		rows, err := tx.Query(ctx, `SELECT original.file_name FROM unnest($1::bigint[]) WITH ORDINALITY AS p(id,ord)
   JOIN LATERAL (SELECT f.file_name FROM photo_files f JOIN library_roots r ON r.id=f.root_id
   WHERE f.photo_id=p.id AND ($2='' OR (r.name=$2 AND ($3='.' OR starts_with(f.rel_path,$3||'/')) AND
     ($4 OR position('/' IN substr(f.rel_path, CASE WHEN $3='.' THEN 1 ELSE char_length($3)+2 END))=0)))
   ORDER BY f.id LIMIT 1) original ON true ORDER BY p.ord LIMIT $5`, ids, root, path, recursive, api.TargetPreviewFileNames)
		if err != nil {
			return err
		}
		preview.FileNames, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return preview, err
}

// TargetBatch is a discriminated app result. Transports serialize its selected
// wire value, not this wrapper. A preview never has a batch or job.
type TargetBatch struct {
	Preview *api.TargetPreview
	Batch   *api.BatchResult
	Queued  *api.QueuedBatch
}

type targetBatchJob struct {
	OperationID int64      `json:"operation_id"`
	IDs         []int64    `json:"ids"`
	Kind        string     `json:"kind"`
	ClientID    string     `json:"client_id"`
	Patch       photoPatch `json:"patch"`
}

const TargetBatchJobType = "target_batch"

func checkOperationJob(ctx context.Context, conn *pgxpool.Conn, opID int64) error {
	var running bool
	err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE type=$1 AND state IN ('queued','running') AND input->'operation_id'=to_jsonb($2::bigint))`, TargetBatchJobType, opID).Scan(&running)
	if err == nil && running {
		return operationConflict("operation still has a pending job")
	}
	return err
}

func (l *Library) runTargetBatch(ctx context.Context, req api.TargetWriteRequest, source, kind string, body any, patch photoPatch, store PhotoOperationFields, offset int) (out TargetBatch, err error) {
	if req.DryRun {
		if err := patch.validateLensProfile(store); err != nil {
			return out, err
		}
		if patch.Collection != nil {
			if err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error { return patch.Collection.accept(ctx, tx, 0) }); err != nil {
				return out, err
			}
		}
		preview, err := l.PreviewTarget(ctx, req.Target, offset)
		if err == nil {
			out.Preview = &preview
		}
		return out, err
	}
	if err := validateTargetShape(req.Target); err != nil {
		return out, err
	}
	id, err := changeUUID(req.WriteRequest)
	if err != nil {
		return out, err
	}
	if err = validateOperationSource(req.WriteRequest, source); err != nil {
		return out, err
	}
	request, err := changeRequest(kind, req.WriteRequest, struct {
		Source string
		Body   any
	}{source, body})
	if err != nil {
		return out, err
	}
	err = l.operationConnection(ctx, id, func(conn *pgxpool.Conn) error {
		if found, err := replayChange(ctx, conn, id, request, &out); found || err != nil {
			return err
		}
		if err := patch.validateLensProfile(store); err != nil {
			return err
		}
		var ids []int64
		if err := pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			var err error
			ids, err = l.ResolveTarget(ctx, tx, req.Target)
			return err
		}); err != nil {
			return err
		}
		if len(ids) == 0 {
			out.Batch = &api.BatchResult{Items: []api.BatchItem{}}
			return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				if err := patch.Collection.accept(ctx, tx, 0); err != nil {
					return err
				}
				return saveChange(ctx, tx, id, request, out)
			})
		}
		opID, err := prepareOperation(ctx, conn, req.WriteRequest, source, kind)
		if err != nil {
			return err
		}
		begin := req.OperationID == nil
		clientID := operationEventClient(req.WriteRequest, source)
		if len(ids) > api.FolderTargetJobThreshold {
			return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				if begin {
					if err := insertOperation(ctx, tx, opID, kind, source, req.WriteRequest); err != nil {
						return err
					}
				}
				if err := patch.Collection.accept(ctx, tx, opID); err != nil {
					return err
				}
				input, err := json.Marshal(targetBatchJob{opID, ids, kind, clientID, patch})
				if err != nil {
					return err
				}
				jobID, err := jobs.EnqueueTx(ctx, tx, TargetBatchJobType, 0, input)
				if err != nil {
					return err
				}
				result := pendingOperationResult(opID, ids)
				for i := range result.Items {
					result.Items[i].Reason = "job did not process this photo"
				}
				if err := saveTargetJobResult(ctx, tx, jobID, result, 0); err != nil {
					return err
				}
				out.Queued = &api.QueuedBatch{JobID: jobID, OperationID: opID, Count: len(ids)}
				return saveChange(ctx, tx, id, request, out)
			})
		}
		result := pendingOperationResult(opID, ids)
		err = commitOperationChunks(ctx, conn, func(ctx context.Context, tx pgx.Tx, result api.BatchResult) error {
			return saveChange(ctx, tx, id, request, TargetBatch{Batch: &result})
		}, &result, func(tx pgx.Tx, offset, end int) ([]api.BatchItem, error) {
			if offset == 0 {
				if begin {
					if err := insertOperation(ctx, tx, opID, kind, source, req.WriteRequest); err != nil {
						return nil, err
					}
				}
				if err := patch.Collection.accept(ctx, tx, opID); err != nil {
					return nil, err
				}
				if err := patch.resolveTags(ctx, tx); err != nil {
					return nil, err
				}
			}
			return patch.applyChunk(ctx, tx, opID, clientID, ids[offset:end], store)
		})
		if err == nil {
			out.Batch = &result
		}
		return err
	})
	return out, err
}

type targetJobResult struct {
	api.BatchResult
	Processed int `json:"processed"`
}

func saveTargetJobResult(ctx context.Context, tx pgx.Tx, jobID int64, result api.BatchResult, processed int) error {
	raw, err := json.Marshal(targetJobResult{result, processed})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE jobs SET result=$2,progress=$3,updated_at=clock_timestamp() WHERE id=$1`, jobID, raw, float64(processed)/float64(len(result.Items)))
	return err
}

// WorkTargetBatches runs one reserved slot. Checkpointing is in the same
// transaction as photo changes, so a reclaimed job resumes at the next chunk.
func (l *Library) WorkTargetBatches(ctx context.Context, queue *jobs.Queue, lease time.Duration) error {
	return queue.WorkClaims(ctx, TargetBatchJobType, lease, l.runTargetJob)
}

func (l *Library) runTargetJob(ctx context.Context, claim jobs.Claim) error {
	var input targetBatchJob
	if err := json.Unmarshal(claim.Input, &input); err != nil {
		return err
	}
	store, release := l.acquireOperationStore(input.Kind)
	defer release()
	return l.operationConnection(ctx, pgtype.UUID{}, func(conn *pgxpool.Conn) error {
		if err := lockOperation(ctx, conn, input.OperationID); err != nil {
			return err
		}
		for {
			done := false
			err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				// Lock the owned lease before touching photos. Cancellation waits for at
				// most this chunk and a stale claimant can never write a checkpoint.
				raw, stop, err := jobs.LockCheckpoint(ctx, tx, claim)
				if err != nil {
					return err
				}
				if stop {
					done = true
					return nil
				}
				var checkpoint targetJobResult
				if err := json.Unmarshal(raw, &checkpoint); err != nil {
					return err
				}
				offset := checkpoint.Processed
				if offset >= len(input.IDs) {
					done = true
					return nil
				}
				if offset == 0 {
					if err := input.Patch.resolveTags(ctx, tx); err != nil {
						return err
					}
					updated, err := json.Marshal(input)
					if err != nil {
						return err
					}
					if _, err := tx.Exec(ctx, `UPDATE jobs SET input=$2 WHERE id=$1`, claim.Job.ID, updated); err != nil {
						return err
					}
				}
				end := min(offset+operationChunkSize, len(input.IDs))
				items, err := input.Patch.applyChunk(ctx, tx, input.OperationID, input.ClientID, input.IDs[offset:end], store)
				if err != nil {
					return err
				}
				setOperationChunk(&checkpoint.BatchResult, offset, items)
				if err := saveTargetJobResult(ctx, tx, claim.Job.ID, checkpoint.BatchResult, end); err != nil {
					return err
				}
				done = end == len(input.IDs)
				return jobs.RecordCheckpoint(ctx, tx, claim)
			})
			if done || err != nil {
				return err
			}
		}
	})
}

func (p photoPatch) applyChunk(ctx context.Context, tx pgx.Tx, opID int64, clientID string, ids []int64, store PhotoOperationFields) ([]api.BatchItem, error) {
	if p.Collection != nil {
		return collectionChunk(ctx, tx, opID, p.Collection.ID, clientID, ids, p.Collection.Add, "", "")
	}
	return editPhotoOperationChunk(ctx, tx, opID, clientID, p.edits(ids), store)
}

func (result TargetBatch) WireResult() any {
	if result.Preview != nil {
		return result.Preview
	}
	if result.Queued != nil {
		return result.Queued
	}
	return result.Batch
}
