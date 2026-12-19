package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"testing"
)

func TestQuickKeyAndContentHash(t *testing.T) {
	const sample = 1 << 20
	data := make([]byte, 2*sample+16)
	data[0], data[len(data)-1] = 1, 2
	input := binary.BigEndian.AppendUint64(nil, uint64(len(data)))
	input = append(input, data[:sample]...)
	input = append(input, data[len(data)-sample:]...)
	key, err := QuickKey(bytes.NewReader(data), int64(len(data)))
	if err != nil || key != sha256.Sum256(input) {
		t.Fatalf("quick key: %x, %v", key, err)
	}
	hash, err := ContentHash(context.Background(), bytes.NewReader(data), int64(len(data)))
	if err != nil || hash != sha256.Sum256(data) {
		t.Fatalf("content hash: %x, %v", hash, err)
	}
	data[sample+1]++
	changed, err := QuickKey(bytes.NewReader(data), int64(len(data)))
	if err != nil || changed != key {
		t.Fatalf("middle-only change should collide: %x, %v", changed, err)
	}
	hash2, err := ContentHash(context.Background(), bytes.NewReader(data), int64(len(data)))
	if err != nil || hash2 == hash {
		t.Fatalf("middle-only change should alter full hash: %x, %v", hash2, err)
	}
}
