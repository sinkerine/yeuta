// Package client decodes Yeuta transport responses.
package client

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/sinkerine/yeuta/api"
)

// ReadPhotoSearch delivers each complete part immediately. It returns an
// error if the stream ends before the advertised number of IDs arrives.
func ReadPhotoSearch(r io.Reader, receive func(api.PhotoSearchPart) error) error {
	decoder := json.NewDecoder(r)
	offset, total := 0, -1
	for {
		var part api.PhotoSearchPart
		err := decoder.Decode(&part)
		if err == io.EOF {
			if offset != total {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if err != nil {
			return err
		}
		if total < 0 {
			total = part.Total
		}
		want := min(api.PhotoSearchPartSize, total-offset)
		if part.Offset != offset || part.Total != total || part.PhotoIDs == nil || len(part.PhotoIDs) != want || (want == 0 && offset != 0) {
			return fmt.Errorf("invalid photo search part at offset %d", offset)
		}
		if err := receive(part); err != nil {
			return err
		}
		offset += len(part.PhotoIDs)
		if offset == total {
			var trailing json.RawMessage
			if err := decoder.Decode(&trailing); err != io.EOF {
				if err != nil {
					return err
				}
				return fmt.Errorf("unexpected record after complete photo search")
			}
			return nil
		}
	}
}
