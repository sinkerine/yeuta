package api

type ChangeKind string

const (
	ChangePhoto      ChangeKind = "photo"
	ChangeEdit       ChangeKind = "edit"
	ChangeCollection ChangeKind = "collection"
	ChangeTag        ChangeKind = "tag"
	ChangeStack      ChangeKind = "stack"
	ChangeJob        ChangeKind = "job"
	ChangeFolder     ChangeKind = "folder"
	ChangeEquipment  ChangeKind = "equipment"
)

// ChangeEvent is the payload of an SSE change event, an invalidation hint without state.
type ChangeEvent struct {
	Kind     ChangeKind `json:"kind"`
	IDs      []int64    `json:"ids"`
	Fields   []string   `json:"fields,omitempty"`
	ClientID string     `json:"client_id,omitempty"`
}
