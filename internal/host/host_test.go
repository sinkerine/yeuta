package host_test

import (
	"context"
	"errors"
	"testing"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/host/hosttest"
)

func TestFakeCatalog(t *testing.T) {
	ctx := t.Context()
	key := host.FileKey{Root: "photos", RelPath: "sample.arw"}
	var catalog host.Catalog = &hosttest.Fake{
		ObservedFilesFunc: func(_ context.Context, folder api.FolderRef) ([]host.File, error) {
			if folder.Root != key.Root || !folder.Recursive {
				t.Fatalf("unexpected scan scope: %+v", folder)
			}
			return []host.File{{Key: key, PhotoID: 42}}, nil
		},
		ObserveFileFunc: func(gotCtx context.Context, observation host.Observation) (host.ObserveResult, error) {
			if gotCtx != ctx || observation.Key != key {
				t.Fatalf("unexpected observation: %+v", observation)
			}
			return host.ObserveResult{File: host.File{Key: key, PhotoID: 42}}, nil
		},
		RecordContentHashFunc: func(_ context.Context, file host.File, digest [32]byte) (int64, error) {
			if file.Key != key || file.PhotoID != 42 || digest[0] != 1 {
				t.Fatalf("unexpected hash update: %+v %v", file, digest)
			}
			return 33, nil // Deduplication selected an existing photo.
		},
		LocalFilesFunc: func(_ context.Context, photoID int64) ([]host.File, error) {
			if photoID != 33 {
				t.Fatalf("photo ID = %d", photoID)
			}
			return nil, api.Error{Code: api.Unavailable, Message: "original is on another computer"}
		},
		MarkMissingFunc: func(_ context.Context, file host.File) error {
			if file.Key != key {
				t.Fatalf("unexpected missing file: %+v", file)
			}
			return nil
		},
	}
	observed, err := catalog.ObservedFiles(ctx, api.FolderRef{Root: key.Root, Recursive: true})
	if err != nil || len(observed) != 1 || observed[0].Key != key {
		t.Fatalf("scan scope: %+v, %v", observed, err)
	}
	result, err := catalog.ObserveFile(ctx, host.Observation{Key: key})
	if err != nil || result.File.PhotoID != 42 || len(result.Compare) != 0 {
		t.Fatalf("observe: %+v, %v", result, err)
	}
	file := result.File
	photoID, err := catalog.RecordContentHash(ctx, file, [32]byte{1})
	if err != nil || photoID != 33 {
		t.Fatalf("hash: %d, %v", photoID, err)
	}
	_, err = catalog.LocalFiles(ctx, photoID)
	var apiErr api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.Unavailable {
		t.Fatalf("local lookup: %v", err)
	}
	if err := catalog.MarkMissing(ctx, file); err != nil {
		t.Fatal(err)
	}
}

func TestFakeCatalogObserveCollision(t *testing.T) {
	digest := [32]byte{2}
	existing := host.File{Key: host.FileKey{Root: "photos", RelPath: "first.arw"}, PhotoID: 42}
	incoming := host.Observation{Key: host.FileKey{Root: "photos", RelPath: "second.arw"}, QuickKey: [32]byte{1}}
	for _, tc := range []struct {
		name         string
		firstArrival bool
		unavailable  bool
	}{
		{name: "existing hash is null"},
		{name: "identical arrivals", firstArrival: true},
		{name: "unavailable original with null hash", unavailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var storedHash *[32]byte
			var catalog host.Catalog = &hosttest.Fake{
				ObserveFileFunc: func(_ context.Context, observation host.Observation) (host.ObserveResult, error) {
					if tc.firstArrival && observation.Key == existing.Key {
						if observation.QuickKey != incoming.QuickKey || observation.ContentHash == nil || *observation.ContentHash != digest {
							t.Fatalf("first observation = %+v", observation)
						}
						storedHash = observation.ContentHash
						return host.ObserveResult{File: existing}, nil
					}
					if observation.Key != incoming.Key || observation.QuickKey != incoming.QuickKey {
						t.Fatalf("observation = %+v", observation)
					}
					if observation.ContentHash == nil || storedHash == nil {
						return host.ObserveResult{Compare: []host.HashCandidate{{PhotoID: existing.PhotoID, ContentHash: storedHash}}}, nil
					}
					if *observation.ContentHash != *storedHash {
						t.Fatal("expected hashes to match")
					}
					return host.ObserveResult{File: host.File{Key: observation.Key, PhotoID: existing.PhotoID}}, nil
				},
				LocalFilesFunc: func(_ context.Context, id int64) ([]host.File, error) {
					if id != existing.PhotoID || storedHash != nil {
						t.Fatalf("unexpected original lookup for %d", id)
					}
					if tc.unavailable {
						return nil, api.Error{Code: api.Unavailable, Message: "original is unavailable"}
					}
					return []host.File{existing}, nil
				},
				RecordContentHashFunc: func(_ context.Context, file host.File, hash [32]byte) (int64, error) {
					if tc.unavailable || file != existing || hash != digest {
						t.Fatalf("unexpected hash update for %+v", file)
					}
					storedHash = &hash
					return file.PhotoID, nil
				},
			}
			if tc.firstArrival {
				// Exercise the order in which two contenders can acquire the quick-key lock.
				first := host.Observation{Key: existing.Key, QuickKey: incoming.QuickKey, ContentHash: &digest}
				result, err := catalog.ObserveFile(t.Context(), first)
				if err != nil || result.File != existing || len(result.Compare) != 0 {
					t.Fatalf("first observation = %+v, %v", result, err)
				}
			}
			result, err := catalog.ObserveFile(t.Context(), incoming)
			if err != nil || result.File != (host.File{}) || len(result.Compare) != 1 || result.Compare[0] != (host.HashCandidate{PhotoID: existing.PhotoID, ContentHash: storedHash}) {
				t.Fatalf("pending observation = %+v, %v", result, err)
			}
			if result.Compare[0].ContentHash == nil {
				files, err := catalog.LocalFiles(t.Context(), result.Compare[0].PhotoID)
				if tc.unavailable {
					var unavailable api.Error
					if len(files) != 0 || !errors.As(err, &unavailable) || unavailable.Code != api.Unavailable {
						t.Fatalf("unavailable originals = %+v, %v", files, err)
					}
					return // Retry only when an original is available or a full hash is known.
				}
				if err != nil || len(files) != 1 {
					t.Fatalf("candidate originals = %+v, %v", files, err)
				}
				if _, err := catalog.RecordContentHash(t.Context(), files[0], digest); err != nil {
					t.Fatal(err)
				}
			}
			retry := incoming
			retry.ContentHash = &digest
			result, err = catalog.ObserveFile(t.Context(), retry)
			if err != nil || len(result.Compare) != 0 || result.File.PhotoID != existing.PhotoID || result.File.Key != incoming.Key {
				t.Fatalf("resolved observation = %+v, %v", result, err)
			}
		})
	}
}
