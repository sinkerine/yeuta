-- +goose Up
DROP INDEX tags_name_unique;
CREATE UNIQUE INDEX tags_name_unique ON tags (casefold(name COLLATE "pg_unicode_fast"));

-- +goose Down
DROP INDEX tags_name_unique;
CREATE UNIQUE INDEX tags_name_unique ON tags (lower(name));
