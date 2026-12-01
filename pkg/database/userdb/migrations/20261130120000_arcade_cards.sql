-- +goose Up
-- +goose StatementBegin

-- The device copy of each arcade card's latest data. CardKey is the card's
-- UID plus its family, built by the caller. Hash names the content-addressed
-- file under the data directory's cards folder; Revision counts the card's
-- writes so a stale copy is never preferred. The table is device state, not
-- per profile: a physical card holds the same data whoever is playing.
CREATE TABLE ArcadeCards (
    CardKey TEXT PRIMARY KEY,
    Family TEXT NOT NULL,
    Hash TEXT NOT NULL,
    Size INTEGER NOT NULL,
    Revision INTEGER NOT NULL,
    UpdatedAt INTEGER NOT NULL
);
CREATE INDEX arcadecards_hash_idx ON ArcadeCards (Hash);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS arcadecards_hash_idx;
DROP TABLE IF EXISTS ArcadeCards;
-- +goose StatementEnd
