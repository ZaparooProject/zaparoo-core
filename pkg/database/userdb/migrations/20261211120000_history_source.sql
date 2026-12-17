-- +goose Up
-- +goose StatementBegin

-- Where each token history entry came from and why a failed one failed.
-- Source is the token source (Reader, API, Playlist and so on) and ReaderID
-- the reader it was scanned on. FailureCategory and FailureMessage are the
-- run failure's client-safe category and message, empty for a success.
-- Older rows keep the empty defaults.
alter table History add column Source text not null default '';
alter table History add column ReaderID text not null default '';
alter table History add column FailureCategory text not null default '';
alter table History add column FailureMessage text not null default '';

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
alter table History drop column FailureMessage;
alter table History drop column FailureCategory;
alter table History drop column ReaderID;
alter table History drop column Source;
-- +goose StatementEnd
