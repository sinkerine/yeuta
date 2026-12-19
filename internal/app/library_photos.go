package app

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
)

func (l *Library) GetPhoto(ctx context.Context, req api.GetPhotoRequest) (api.Photo, error) {
	if req.PhotoID <= 0 {
		return api.Photo{}, invalid("photo_id must be positive")
	}
	var p api.Photo
	m := &p.Metadata
	err := l.pool.QueryRow(ctx, `SELECT p.id,revision,rating,flag,color_label, captured_at,
  coalesce(captured_local::text,''),coalesce(camera_make,''),coalesce(camera_model,''),coalesce(lens_name,''),coalesce(lens_id,''),
  coalesce(iso,0),coalesce(aperture,0),coalesce(shutter_seconds,0),coalesce(focal_mm,0),CASE orientation WHEN 1 THEN 'landscape' WHEN 2 THEN 'portrait' WHEN 3 THEN 'square' ELSE '' END,
  coalesce(width,0),coalesce(height,0),exif,coalesce(camera_profile_id,''),coalesce(lens_profile_id,''),
  coalesce(lens_profile_override,''),develop_status,coalesce(error,''),imported_at,edited_at,
  coalesce((SELECT jsonb_agg(t.name ORDER BY t.name) FROM photo_tags pt JOIN tags t ON t.id=pt.tag_id WHERE pt.photo_id=p.id),'[]'),
  coalesce((SELECT jsonb_agg(jsonb_build_object('id',f.id,'root',r.name,'computer',c.name,'rel_path',f.rel_path,
   'file_name',f.file_name,'size',f.size,'mtime',f.mtime,'available',f.available) ORDER BY f.id)
   FROM photo_files f JOIN library_roots r ON r.id=f.root_id JOIN computers c ON c.id=r.computer_id WHERE f.photo_id=p.id),'[]')
  FROM photos p WHERE p.id=$1`, req.PhotoID).Scan(&p.ID, &p.Revision, &p.Rating, &p.Flag, &p.ColorLabel, &m.CapturedAt,
		&m.CapturedLocal, &m.CameraMake, &m.CameraModel, &m.LensName, &m.LensID, &m.ISO, &m.Aperture, &m.ShutterSeconds, &m.FocalMM, &m.Orientation,
		&m.Width, &m.Height, &m.EXIF, &p.CameraProfileID, &p.LensProfileID, &p.LensProfileOverride, &p.DevelopStatus, &p.Error, &p.ImportedAt, &p.EditedAt, &p.Tags, &p.Files)
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound("photo not found")
	}
	return p, err
}
