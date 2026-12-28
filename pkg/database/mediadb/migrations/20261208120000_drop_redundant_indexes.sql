-- +goose Up
-- Each of these indexes covers a leading prefix of another index on the same
-- table, so it answers nothing the other cannot, and every row written had to
-- update it as well: one more b-tree, and one more page to flush per write on
-- storage where each page write waits for the card.
--   tags_tagtype_idx (TypeDBID): tags_type_tag_idx (TypeDBID, Tag)
--   mediaproperties_media_idx (MediaDBID): UNIQUE(MediaDBID, TypeTagDBID)
--   mediatitleproperties_title_idx (MediaTitleDBID): UNIQUE(MediaTitleDBID, TypeTagDBID)
--   mediablobs_hash_idx (Hash): UNIQUE(Hash)
DROP INDEX IF EXISTS tags_tagtype_idx;
DROP INDEX IF EXISTS mediaproperties_media_idx;
DROP INDEX IF EXISTS mediatitleproperties_title_idx;
DROP INDEX IF EXISTS mediablobs_hash_idx;

-- +goose Down
CREATE INDEX IF NOT EXISTS mediablobs_hash_idx ON MediaBlobs(Hash);
CREATE INDEX IF NOT EXISTS mediatitleproperties_title_idx ON MediaTitleProperties(MediaTitleDBID);
CREATE INDEX IF NOT EXISTS mediaproperties_media_idx ON MediaProperties(MediaDBID);
CREATE INDEX IF NOT EXISTS tags_tagtype_idx ON Tags(TypeDBID);
