package api

import (
	"encoding/json"
	"testing"
)

func TestChangeEventAndFolderProblemsWire(t *testing.T) {
	event, err := json.Marshal(ChangeEvent{Kind: ChangePhoto, IDs: []int64{12, 13}, Fields: []string{"rating"}, ClientID: "client"})
	if err != nil || string(event) != `{"kind":"photo","ids":[12,13],"fields":["rating"],"client_id":"client"}` {
		t.Fatalf("event=%s, err=%v", event, err)
	}
	folder, err := json.Marshal(LibraryFolder{Problems: []FolderProblem{{Path: "paused.arw", Code: FolderProblemIncomplete, Reason: "copy has not finished"}}})
	if err != nil || string(folder) != `{"root":"","path":"","computer":"","photo_count":0,"watched":false,"problems":[{"path":"paused.arw","code":"incomplete","reason":"copy has not finished"}]}` {
		t.Fatalf("folder=%s, err=%v", folder, err)
	}
}
