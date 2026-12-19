package ingest

import (
	"context"
	"fmt"
	"os"
	"path"

	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
)

// ProfileMatcher is the equipment snapshot used for one original.
type ProfileMatcher interface {
	Match(makeName, model, lensName string) (cameraID, lensID string)
	AcceptsRawExtension(cameraID, extension string) bool
}

// IngestARW inspects a settled, caller-owned original, resolves its Develop
// status, and publishes only after identity is established. It returns the
// inspection for embedded preview extraction. The opener must be confined to
// configured roots; it is used to verify the path and compare existing originals.
func IngestARW(ctx context.Context, catalog host.Catalog, open OpenOriginal, profiles ProfileMatcher, original *os.File, observation host.Observation) (ARW, host.File, error) {
	stat, err := original.Stat()
	if err != nil {
		return ARW{}, host.File{}, err
	}
	if !stat.Mode().IsRegular() {
		return ARW{}, host.File{}, fmt.Errorf("original is not a regular file")
	}
	if !observation.MTime.IsZero() && (observation.Size != stat.Size() || !observation.MTime.Equal(stat.ModTime())) {
		return ARW{}, host.File{}, ErrOriginalChanged
	}
	inspected, err := InspectARW(original, stat.Size())
	if err != nil {
		return ARW{}, host.File{}, err
	}
	observation.Size, observation.MTime = stat.Size(), stat.ModTime()
	observation.Metadata = inspected.Metadata
	m := inspected.Metadata
	observation.CameraProfileID, observation.LensProfileID = profiles.Match(m.CameraMake, m.CameraModel, m.LensName)
	switch {
	case observation.CameraProfileID == "":
		observation.DevelopStatus, observation.Error = "no_profile", equipment.NoCameraProfileReason
	case !profiles.AcceptsRawExtension(observation.CameraProfileID, path.Ext(observation.Key.RelPath)):
		observation.DevelopStatus, observation.Error = "unsupported_raw", "RAW extension is not supported by the matching camera profile"
	default:
		observation.DevelopStatus, observation.Error = "ready", ""
	}
	file, err := identifyOpened(ctx, catalog, open, original, observation)
	if err != nil {
		return ARW{}, host.File{}, err
	}
	return inspected, file, nil
}
