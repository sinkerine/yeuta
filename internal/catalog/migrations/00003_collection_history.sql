-- +goose Up
ALTER TABLE operations ADD COLUMN collection_id bigint;
ALTER TABLE collections ADD COLUMN next_position bigint NOT NULL DEFAULT 0;
UPDATE collections c SET next_position=coalesce((SELECT max(position)+1 FROM collection_photos WHERE collection_id=c.id),0);

-- +goose Down
ALTER TABLE collections DROP COLUMN next_position;
ALTER TABLE operations DROP COLUMN collection_id;
