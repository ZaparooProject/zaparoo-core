-- +goose Up
-- MediaTagWriters and MediaTitleTagWriters record which scraper wrote each
-- tag link, so a later run of that scraper can withdraw the tags its source
-- no longer reports. A link stays while any writer claims it. Title claims are
-- kept per media row, because a scraper can describe the same title
-- differently from each of its files. Links without a writer, from the
-- scanner, a manual edit or a scrape before this table existed, are never
-- withdrawn. ScrapeSources interns the scraper IDs.

CREATE TABLE ScrapeSources (
    DBID     INTEGER PRIMARY KEY,
    SourceID TEXT NOT NULL UNIQUE
);

CREATE TABLE MediaTagWriters (
    MediaDBID  INTEGER NOT NULL,
    TagDBID    INTEGER NOT NULL,
    SourceDBID INTEGER NOT NULL,
    PRIMARY KEY (MediaDBID, TagDBID, SourceDBID),
    FOREIGN KEY (MediaDBID, TagDBID) REFERENCES MediaTags(MediaDBID, TagDBID) ON DELETE CASCADE,
    FOREIGN KEY (SourceDBID) REFERENCES ScrapeSources(DBID) ON DELETE CASCADE
) WITHOUT ROWID;

CREATE TABLE MediaTitleTagWriters (
    MediaTitleDBID INTEGER NOT NULL,
    TagDBID        INTEGER NOT NULL,
    SourceDBID     INTEGER NOT NULL,
    MediaDBID      INTEGER NOT NULL,
    PRIMARY KEY (MediaTitleDBID, TagDBID, SourceDBID, MediaDBID),
    FOREIGN KEY (MediaTitleDBID, TagDBID) REFERENCES MediaTitleTags(MediaTitleDBID, TagDBID) ON DELETE CASCADE,
    FOREIGN KEY (MediaDBID) REFERENCES Media(DBID) ON DELETE CASCADE,
    FOREIGN KEY (SourceDBID) REFERENCES ScrapeSources(DBID) ON DELETE CASCADE
) WITHOUT ROWID;

CREATE INDEX mediatitletagwriters_media_idx ON MediaTitleTagWriters(MediaDBID, SourceDBID);

-- +goose Down
DROP TABLE IF EXISTS MediaTitleTagWriters;
DROP TABLE IF EXISTS MediaTagWriters;
DROP TABLE IF EXISTS ScrapeSources;
