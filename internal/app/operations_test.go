package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/change"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func operationsFixture(t *testing.T, count int) (*Library, *pgxpool.Pool) {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), testdb.Open(t))
	operationMust(t, err)
	t.Cleanup(pool.Close)
	operationMust(t, catalog.Migrate(t.Context(), pool))
	_, err = pool.Exec(t.Context(), `INSERT INTO photos(quick_key) SELECT decode(repeat('00',32),'hex') FROM generate_series(1,$1); INSERT INTO tags(name) VALUES('a'),('b')`, pgx.QueryExecModeSimpleProtocol, count)
	operationMust(t, err)
	return &Library{pool: pool}, pool
}

func operationMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func operationCode(t *testing.T, err error, code api.ErrorCode) {
	t.Helper()
	var e api.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func photoOperation(id int64, fields string) OperationEdit {
	var edit OperationEdit
	edit.PhotoID = id
	if err := json.Unmarshal([]byte(fields), &edit.Fields); err != nil {
		panic(err)
	}
	return edit
}

func operationPhoto(t *testing.T, pool *pgxpool.Pool, id int64, rating int, flag, label string, revision int64, tags string) {
	t.Helper()
	var r int
	var f, l, s string
	var v int64
	operationMust(t, pool.QueryRow(t.Context(), `SELECT rating,flag,color_label,revision,coalesce((SELECT string_agg(tag_id::text,',' ORDER BY tag_id) FROM photo_tags WHERE photo_id=photos.id),'') FROM photos WHERE id=$1`, id).Scan(&r, &f, &l, &v, &s))
	if r != rating || f != flag || l != label || v != revision || s != tags {
		t.Fatalf("photo %d: got %d %s %s rev %d tags %q; want %d %s %s rev %d tags %q", id, r, f, l, v, s, rating, flag, label, revision, tags)
	}
}

func TestOperationsUndoRedoAndContinuation(t *testing.T) {
	for _, olderFirst := range []bool{false, true} {
		name := "reverse order"
		if olderFirst {
			name = "keep overlapping edit"
		}
		t.Run(name, func(t *testing.T) {
			lib, pool := operationsFixture(t, 2)
			ctx := t.Context()
			alice := api.WriteRequest{ClientID: "alice", ClientName: "Alice"}
			bob := api.WriteRequest{ClientID: "bob", ClientName: "Bob"}
			record := func(w api.WriteRequest, src string, edits ...OperationEdit) api.BatchResult {
				t.Helper()
				got, err := lib.RecordOperation(ctx, w, src, "metadata", edits, PhotoOperationFields{})
				operationMust(t, err)
				if got.Applied != len(edits) || got.Skipped != 0 || got.Failed != 0 || len(got.Items) != len(edits) {
					t.Fatalf("record = %+v", got)
				}
				return got
			}
			toggle := func(w api.WriteRequest, id int64, redo bool, applied, skipped int) api.BatchResult {
				t.Helper()
				got, err := lib.UndoOperation(ctx, w, "web", id, redo, operationTestStore)
				operationMust(t, err)
				if got.OperationID != id || got.Applied != applied || got.Skipped != skipped || got.Failed != 0 || len(got.Items) != applied+skipped {
					t.Fatalf("toggle = %+v", got)
				}
				return got
			}
			a := record(alice, "web", photoOperation(1, `{"rating":2,"flag":"pick","color_label":"red","tag:1":true}`))
			next := alice
			next.OperationID = &a.OperationID
			other := bob
			other.OperationID = &a.OperationID
			_, err := lib.RecordOperation(ctx, other, "web", "metadata", []OperationEdit{photoOperation(2, `{"rating":1}`)}, PhotoOperationFields{})
			operationCode(t, err, api.Conflict)
			if got := record(next, "web", photoOperation(2, `{"rating":2}`), photoOperation(1, `{"rating":3}`)); got.OperationID != a.OperationID {
				t.Fatalf("continuation = %+v", got)
			}
			var snapshots bool
			operationMust(t, pool.QueryRow(ctx, `SELECT before = '{"rating":0,"flag":"none","color_label":"none","tag:1":false}'::jsonb AND after = '{"rating":3,"flag":"pick","color_label":"red","tag:1":true}'::jsonb FROM operation_items WHERE operation_id=$1 AND photo_id=1`, a.OperationID).Scan(&snapshots))
			if !snapshots {
				t.Fatal("wrong before/after snapshots")
			}
			record(api.WriteRequest{ClientName: "Bob"}, "mcp", photoOperation(1, `{"tag:2":true}`))
			b := record(alice, "web", photoOperation(2, `{"rating":4}`), photoOperation(1, `{"rating":5}`))
			_, err = lib.UndoOperation(ctx, bob, "web", a.OperationID, false, operationTestStore)
			operationCode(t, err, api.Conflict)
			if olderFirst {
				got := toggle(alice, a.OperationID, false, 0, 2)
				for _, item := range got.Items {
					if item.Status != "skipped" || !strings.Contains(item.Reason, "rating") {
						t.Fatalf("item = %+v", item)
					}
				}
				operationPhoto(t, pool, 1, 5, "pick", "red", 4, "1,2")
				operationPhoto(t, pool, 2, 4, "none", "none", 2, "")
				toggle(alice, a.OperationID, true, 0, 0)
				operationPhoto(t, pool, 1, 5, "pick", "red", 4, "1,2")
				return
			}
			toggle(alice, b.OperationID, false, 2, 0)
			operationPhoto(t, pool, 1, 3, "pick", "red", 5, "1,2")
			operationPhoto(t, pool, 2, 2, "none", "none", 3, "")
			toggle(alice, a.OperationID, false, 2, 0)
			operationPhoto(t, pool, 1, 0, "none", "none", 6, "2")
			operationPhoto(t, pool, 2, 0, "none", "none", 4, "")
			_, err = lib.RecordOperation(ctx, next, "web", "metadata", []OperationEdit{photoOperation(2, `{"rating":1}`)}, PhotoOperationFields{})
			operationCode(t, err, api.Conflict)
			toggle(alice, a.OperationID, true, 2, 0)
			operationPhoto(t, pool, 1, 3, "pick", "red", 7, "1,2")
			operationPhoto(t, pool, 2, 2, "none", "none", 5, "")
			toggle(alice, b.OperationID, true, 2, 0)
			operationPhoto(t, pool, 1, 5, "pick", "red", 8, "1,2")
			operationPhoto(t, pool, 2, 4, "none", "none", 6, "")
			sys := record(api.WriteRequest{}, "system", photoOperation(2, `{"flag":"reject"}`))
			toggle(bob, sys.OperationID, false, 1, 0)
			operationPhoto(t, pool, 2, 4, "none", "none", 8, "")
			list, err := lib.ListOperations(ctx, 0, 20)
			operationMust(t, err)
			if len(list) != 4 || list[0].ID != sys.OperationID || list[0].Source != "system" || list[0].State != "undone" || list[3].ID != a.OperationID || list[3].ClientID != "alice" || list[3].ClientName != "Alice" || list[3].State != "applied" || list[3].Type != "metadata" || list[3].CreatedAt.IsZero() {
				t.Fatalf("list = %+v", list)
			}
			page, err := lib.ListOperations(ctx, sys.OperationID, 1)
			operationMust(t, err)
			if len(page) != 1 || page[0].ID != b.OperationID {
				t.Fatalf("page = %+v", page)
			}
		})
	}
}

func operationTestStore(kind string) OperationFieldStore {
	if kind == "metadata" {
		return PhotoOperationFields{}
	}
	return nil
}

func operationRace[R any](t *testing.T, fns ...func() (R, error)) ([]R, []error) {
	t.Helper()
	results := make([]R, len(fns))
	errs := make([]error, len(fns))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; results[i], errs[i] = fn() }()
	}
	close(start)
	wg.Wait()
	return results, errs
}

func TestOperationsReplayAndRaces(t *testing.T) {
	lib, pool := operationsFixture(t, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	listen, err := pool.Acquire(ctx)
	operationMust(t, err)
	defer listen.Release()
	_, err = listen.Exec(ctx, `LISTEN `+change.Channel)
	operationMust(t, err)
	w := api.WriteRequest{ClientID: "alice", ClientName: "Alice", ChangeID: "aaaaaaaa-0000-0000-0000-000000000001"}
	edits := []OperationEdit{photoOperation(2, `{"rating":3}`), photoOperation(1, `{"rating":3}`)}
	record := func() (api.BatchResult, error) {
		return lib.RecordOperation(ctx, w, "web", "metadata", edits, PhotoOperationFields{})
	}
	event := func(client string, ids ...int64) {
		t.Helper()
		n, err := listen.Conn().WaitForNotification(ctx)
		operationMust(t, err)
		var e api.ChangeEvent
		operationMust(t, json.Unmarshal([]byte(n.Payload), &e))
		if e.Kind != api.ChangePhoto || e.ClientID != client || !reflect.DeepEqual(e.IDs, ids) || !reflect.DeepEqual(e.Fields, []string{"rating"}) {
			t.Fatalf("event = %+v", e)
		}
	}
	results, errs := operationRace(t, record, record)
	for _, err := range errs {
		operationMust(t, err)
	}
	first := results[0]
	if first.Applied != 2 || first.Items[0].PhotoID != 1 || !reflect.DeepEqual(first, results[1]) {
		t.Fatalf("replays = %+v", results)
	}
	event("alice", 1, 2)
	operationPhoto(t, pool, 1, 3, "none", "none", 1, "")
	_, err = lib.RecordOperation(ctx, w, "web", "metadata", []OperationEdit{photoOperation(1, `{"rating":5}`)}, PhotoOperationFields{})
	operationCode(t, err, api.Conflict)
	id := first.OperationID
	u := api.WriteRequest{ClientID: "alice", ClientName: "Alice", ChangeID: "aaaaaaaa-0000-0000-0000-000000000002"}
	undo := func() (api.BatchResult, error) {
		return lib.UndoOperation(ctx, u, "web", id, false, operationTestStore)
	}
	results, errs = operationRace(t, record, undo, undo)
	for _, err := range errs {
		operationMust(t, err)
	}
	if !reflect.DeepEqual(results[0], first) || results[1].Applied != 2 || !reflect.DeepEqual(results[1], results[2]) {
		t.Fatalf("race = %+v", results)
	}
	event("alice", 1, 2)
	operationPhoto(t, pool, 1, 0, "none", "none", 2, "")
	operationPhoto(t, pool, 2, 0, "none", "none", 2, "")
	_, err = lib.UndoOperation(ctx, u, "web", id, true, operationTestStore)
	operationCode(t, err, api.Conflict)
	plain := api.WriteRequest{ClientID: "alice", ClientName: "Alice"}
	got, err := lib.UndoOperation(ctx, plain, "web", id, true, operationTestStore)
	operationMust(t, err)
	if got.Applied != 2 {
		t.Fatal(got)
	}
	event("alice", 1, 2)
	undoPlain := func() (api.BatchResult, error) {
		return lib.UndoOperation(ctx, plain, "web", id, false, operationTestStore)
	}
	results, errs = operationRace(t, undoPlain, undoPlain)
	if errs[0] != nil {
		results[0], results[1], errs[0], errs[1] = results[1], results[0], errs[1], errs[0]
	}
	operationMust(t, errs[0])
	operationCode(t, errs[1], api.Conflict)
	if results[0].Applied != 2 {
		t.Fatal(results)
	}
	event("alice", 1, 2)
	got, err = lib.UndoOperation(ctx, plain, "web", id, true, operationTestStore)
	operationMust(t, err)
	if got.Applied != 2 {
		t.Fatal(got)
	}
	event("alice", 1, 2)
	edit := func() (api.BatchResult, error) {
		return lib.RecordOperation(ctx, api.WriteRequest{ClientID: "bob", ClientName: "Bob"}, "web", "metadata", []OperationEdit{photoOperation(2, `{"rating":5}`), photoOperation(1, `{"rating":5}`)}, PhotoOperationFields{})
	}
	results, errs = operationRace(t, undoPlain, edit)
	for _, err := range errs {
		operationMust(t, err)
	}
	if results[1].Applied != 2 {
		t.Fatal(results)
	}
	revision := int64(6)
	if results[0].Applied == 2 {
		event("alice", 1, 2)
		revision = 7
	} else if results[0].Skipped != 2 {
		t.Fatal(results)
	}
	event("bob", 1, 2)
	for id := int64(1); id <= 2; id++ {
		operationPhoto(t, pool, id, 5, "none", "none", revision, "")
	}
	short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	_, err = listen.Conn().WaitForNotification(short)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected notification: %v", err)
	}
}

func TestOperationsChunkFailureAndLimits(t *testing.T) {
	lib, pool := operationsFixture(t, 1001)
	ctx := t.Context()
	w := api.WriteRequest{ClientID: "alice", ClientName: "Alice", ChangeID: "aaaaaaaa-0000-0000-0000-000000000003"}
	edits := make([]OperationEdit, 1001)
	for i := range edits {
		edits[i] = photoOperation(int64(i+1), `{"rating":1}`)
	}
	_, err := lib.RecordOperation(ctx, w, "web", "metadata", edits, PhotoOperationFields{})
	operationCode(t, err, api.TooMany)
	_, err = pool.Exec(ctx, `CREATE FUNCTION fail_operation_chunk() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.id=205 THEN RAISE EXCEPTION 'chunk test'; END IF; RETURN NEW; END $$; CREATE TRIGGER fail_operation_chunk BEFORE UPDATE ON photos FOR EACH ROW EXECUTE FUNCTION fail_operation_chunk()`)
	operationMust(t, err)
	got, err := lib.RecordOperation(ctx, w, "web", "metadata", edits[:1000], PhotoOperationFields{})
	operationMust(t, err)
	if got.Applied != 200 || got.Failed != 800 || got.OperationID == 0 || len(got.Items) != 1000 || got.Items[204].Status != "failed" || got.Items[204].Reason == "" {
		t.Fatalf("result counts = %d/%d, items = %d", got.Applied, got.Failed, len(got.Items))
	}
	for i, item := range got.Items {
		want := api.BatchItem{PhotoID: int64(i + 1), Status: "applied"}
		if i >= 200 {
			want.Status, want.Reason = "failed", "the photo's transaction could not be committed"
		}
		if i >= 400 {
			want.Reason = "not applied: an earlier chunk could not be committed"
		}
		if item != want {
			t.Fatalf("item %d: %+v, want %+v", i, item, want)
		}
	}
	operationPhoto(t, pool, 200, 1, "none", "none", 1, "")
	operationPhoto(t, pool, 201, 0, "none", "none", 0, "")
	operationPhoto(t, pool, 1000, 0, "none", "none", 0, "")
	_, err = pool.Exec(ctx, `DROP TRIGGER fail_operation_chunk ON photos`)
	operationMust(t, err)
	replay, err := lib.RecordOperation(ctx, w, "web", "metadata", edits[:1000], PhotoOperationFields{})
	operationMust(t, err)
	if !reflect.DeepEqual(replay, got) {
		t.Fatal("partial result did not replay")
	}
	u, err := lib.UndoOperation(ctx, api.WriteRequest{ClientID: "alice", ClientName: "Alice"}, "web", got.OperationID, false, operationTestStore)
	operationMust(t, err)
	if u.Applied != 200 || len(u.Items) != 200 {
		t.Fatalf("undo counts = %d/%d", u.Applied, len(u.Items))
	}
	operationPhoto(t, pool, 200, 0, "none", "none", 2, "")
	w.ChangeID = ""
	full, err := lib.RecordOperation(ctx, w, "web", "metadata", edits[:1000], PhotoOperationFields{})
	operationMust(t, err)
	if full.Applied != 1000 {
		t.Fatal(full.Applied)
	}
	operationPhoto(t, pool, 1000, 1, "none", "none", 1, "")
	_, err = pool.Exec(ctx, `CREATE TRIGGER fail_operation_chunk BEFORE UPDATE ON photos FOR EACH ROW EXECUTE FUNCTION fail_operation_chunk()`)
	operationMust(t, err)
	partial, err := lib.UndoOperation(ctx, w, "web", full.OperationID, false, operationTestStore)
	operationMust(t, err)
	if partial.Applied != 200 || partial.Failed != 800 {
		t.Fatalf("partial undo = %d/%d", partial.Applied, partial.Failed)
	}
	operationPhoto(t, pool, 201, 1, "none", "none", 1, "")
	operationPhoto(t, pool, 200, 0, "none", "none", 4, "")
	redo, err := lib.UndoOperation(ctx, w, "web", full.OperationID, true, operationTestStore)
	operationMust(t, err)
	if redo.Applied != 200 || len(redo.Items) != 200 {
		t.Fatalf("partial redo = %d/%d", redo.Applied, len(redo.Items))
	}
	operationPhoto(t, pool, 200, 1, "none", "none", 5, "")
}

func TestOperationsReplayRejectsDifferentFieldEncoding(t *testing.T) {
	lib, pool := operationsFixture(t, 1)
	w := api.WriteRequest{ClientID: "alice", ClientName: "Alice", ChangeID: "aaaaaaaa-0000-0000-0000-000000000004"}
	record := func(raw string) (api.BatchResult, error) {
		return lib.RecordOperation(t.Context(), w, "web", "metadata", []OperationEdit{photoOperation(1, raw)}, PhotoOperationFields{})
	}
	first, err := record(`{"rating":2}`)
	operationMust(t, err)
	if first.Applied != 1 {
		t.Fatal(first)
	}
	// Go's integer decoder rejects 2.0, even though JSONB compares it equal to 2.
	_, err = record(`{"rating":2.0}`)
	operationCode(t, err, api.Conflict)
	operationPhoto(t, pool, 1, 2, "none", "none", 1, "")
}

func TestOperationsItemFailuresAndRedoConflict(t *testing.T) {
	lib, pool := operationsFixture(t, 4)
	ctx := t.Context()
	w := api.WriteRequest{ClientID: "alice", ClientName: "Alice"}
	got, err := lib.RecordOperation(ctx, w, "web", "metadata", []OperationEdit{
		photoOperation(1, `{"rating":3,"tag:1":true}`), photoOperation(2, `{"flag":"pick","tag:999":true}`),
		photoOperation(3, `{"rating":0}`), photoOperation(5, `{"rating":3}`), photoOperation(4, `{"rating":3}`),
	}, PhotoOperationFields{})
	operationMust(t, err)
	want := []api.BatchItem{{PhotoID: 1, Status: "applied", Reason: ""}, {PhotoID: 2, Status: "failed", Reason: "tag not found"}, {PhotoID: 3, Status: "skipped", Reason: "no change"}, {PhotoID: 4, Status: "applied", Reason: ""}, {PhotoID: 5, Status: "failed", Reason: "photo not found"}}
	if got.Applied != 2 || got.Failed != 2 || got.Skipped != 1 || !reflect.DeepEqual(got.Items, want) {
		t.Fatalf("record = %+v", got)
	}
	operationPhoto(t, pool, 2, 0, "none", "none", 0, "")
	operationPhoto(t, pool, 3, 0, "none", "none", 0, "")
	_, err = pool.Exec(ctx, `DELETE FROM photos WHERE id=4`)
	operationMust(t, err)
	undone, err := lib.UndoOperation(ctx, w, "web", got.OperationID, false, operationTestStore)
	operationMust(t, err)
	if undone.Applied != 1 || undone.Skipped != 1 || !reflect.DeepEqual(undone.Items, []api.BatchItem{{PhotoID: 1, Status: "applied", Reason: ""}, {PhotoID: 4, Status: "skipped", Reason: "photo not found"}}) {
		t.Fatalf("undo = %+v", undone)
	}
	operationPhoto(t, pool, 1, 0, "none", "none", 2, "")
	edit, err := lib.RecordOperation(ctx, api.WriteRequest{ClientID: "bob", ClientName: "Bob"}, "web", "metadata", []OperationEdit{photoOperation(1, `{"tag:1":true}`)}, PhotoOperationFields{})
	operationMust(t, err)
	if edit.Applied != 1 {
		t.Fatal(edit)
	}
	re, err := lib.UndoOperation(ctx, w, "web", got.OperationID, true, operationTestStore)
	operationMust(t, err)
	if re.Skipped != 1 || !reflect.DeepEqual(re.Items, []api.BatchItem{{PhotoID: 1, Status: "skipped", Reason: "changed elsewhere: tag:1"}}) {
		t.Fatalf("redo = %+v", re)
	}
	operationPhoto(t, pool, 1, 0, "none", "none", 3, "1")
}

func TestOperationsOwnByTransportIdentity(t *testing.T) {
	lib, pool := operationsFixture(t, 3)
	ctx := t.Context()
	first := api.WriteRequest{ClientName: "agent-a", ClientID: "not-an-agent-identity"}
	second := api.WriteRequest{ClientName: "agent-b", ClientID: first.ClientID}
	ui := api.WriteRequest{ClientID: "ui", ClientName: first.ClientName}
	edit := func(req api.WriteRequest, source string, id int64, value string) (api.BatchResult, error) {
		return lib.RecordOperation(ctx, req, source, "metadata", []OperationEdit{photoOperation(id, value)}, PhotoOperationFields{})
	}
	agent, err := edit(first, "mcp", 1, `{"rating":3}`)
	operationMust(t, err)
	if agent.Applied != 1 {
		t.Fatal(agent)
	}
	_, err = edit(api.WriteRequest{ClientID: first.ClientID}, "mcp", 1, `{"flag":"pick"}`)
	operationCode(t, err, api.InvalidArgument)
	_, err = edit(api.WriteRequest{ClientName: first.ClientName}, "web", 1, `{"flag":"pick"}`)
	operationCode(t, err, api.InvalidArgument)
	second.OperationID = &agent.OperationID
	_, err = edit(second, "mcp", 1, `{"flag":"pick"}`)
	operationCode(t, err, api.Conflict)
	first.OperationID = &agent.OperationID
	first.ClientID = "different-body-client-id"
	cont, err := edit(first, "mcp", 1, `{"flag":"pick"}`)
	operationMust(t, err)
	if cont.Applied != 1 || cont.OperationID != agent.OperationID {
		t.Fatal(cont)
	}
	first.OperationID, second.OperationID = nil, nil
	ownUI, err := edit(ui, "desktop", 2, `{"rating":2}`)
	operationMust(t, err)
	system, err := edit(api.WriteRequest{}, "system", 3, `{"rating":1}`)
	operationMust(t, err)
	for _, tc := range []struct {
		req    api.WriteRequest
		source string
		id     int64
		redo   bool
		code   api.ErrorCode
		photo  int64
		rating int
		flag   string
		rev    int64
	}{
		{second, "mcp", agent.OperationID, false, api.Conflict, 1, 3, "pick", 2},
		{first, "mcp", ownUI.OperationID, false, api.Conflict, 2, 2, "none", 1},
		{api.WriteRequest{ClientID: "other", ClientName: "Other"}, "web", ownUI.OperationID, false, api.Conflict, 2, 2, "none", 1},
		{ui, "web", ownUI.OperationID, false, "", 2, 0, "none", 2},
		{first, "mcp", agent.OperationID, false, "", 1, 0, "none", 3},
		{second, "mcp", agent.OperationID, true, api.Conflict, 1, 0, "none", 3},
		{ui, "desktop", agent.OperationID, true, "", 1, 3, "pick", 4},
		{ui, "web", agent.OperationID, false, "", 1, 0, "none", 5},
		{second, "mcp", system.OperationID, false, "", 3, 0, "none", 2},
		{ui, "desktop", system.OperationID, true, "", 3, 1, "none", 3},
	} {
		got, err := lib.UndoOperation(ctx, tc.req, tc.source, tc.id, tc.redo, operationTestStore)
		if tc.code != "" {
			operationCode(t, err, tc.code)
		} else {
			operationMust(t, err)
			if got.Applied != 1 || got.Items[0].PhotoID != tc.photo {
				t.Fatal(got)
			}
		}
		operationPhoto(t, pool, tc.photo, tc.rating, tc.flag, "none", tc.rev, "")
	}
	ops, err := lib.ListOperations(ctx, 0, 3)
	operationMust(t, err)
	if len(ops) != 3 || ops[2].ID != agent.OperationID || ops[2].Source != "mcp" || ops[2].ClientName != "agent-a" || ops[2].ClientID != "" {
		t.Fatalf("operations: %+v", ops)
	}
}
