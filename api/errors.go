package api

type ErrorCode string

const (
	InvalidArgument ErrorCode = "invalid_argument"
	ForbiddenOrigin ErrorCode = "forbidden_origin"
	NotFound        ErrorCode = "not_found"
	Conflict        ErrorCode = "conflict"
	Unavailable     ErrorCode = "unavailable"
	TooMany         ErrorCode = "too_many"
	StorageFull     ErrorCode = "storage_full"
)

type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Details any       `json:"details"`
}

func (e Error) Error() string { return string(e.Code) + ": " + e.Message }

type ErrorResponse struct {
	Error Error `json:"error"`
}
