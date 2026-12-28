-- +goose Up
-- MediaTitlePropertyWriters records which scraper wrote each title property,
-- and from which of its files, so a later run of that scraper can withdraw a
-- property its source no longer reports. A property stays while any writer
-- claims it. Properties without a writer, from a scrape before this table
-- existed or from the user, are never withdrawn.

CREATE TABLE MediaTitlePropertyWriters (
    MediaTitleDBID INTEGER NOT NULL,
    TypeTagDBID    INTEGER NOT NULL,
    SourceDBID     INTEGER NOT NULL,
    MediaDBID      INTEGER NOT NULL,
    PRIMARY KEY (MediaTitleDBID, TypeTagDBID, SourceDBID, MediaDBID),
    FOREIGN KEY (MediaTitleDBID, TypeTagDBID)
        REFERENCES MediaTitleProperties(MediaTitleDBID, TypeTagDBID) ON DELETE CASCADE,
    FOREIGN KEY (MediaDBID) REFERENCES Media(DBID) ON DELETE CASCADE,
    FOREIGN KEY (SourceDBID) REFERENCES ScrapeSources(DBID) ON DELETE CASCADE
) WITHOUT ROWID;

CREATE INDEX mediatitlepropertywriters_media_idx ON MediaTitlePropertyWriters(MediaDBID, SourceDBID);

-- +goose Down
DROP TABLE IF EXISTS MediaTitlePropertyWriters;
