-- +goose Up
-- +goose StatementBegin

-- Per-profile overrides for the time bank and the daily launch limit. NULL
-- inherits the global setting, as the other limit overrides do.
ALTER TABLE Profiles ADD COLUMN BankEnabled integer;
ALTER TABLE Profiles ADD COLUMN BankDeposit text;
ALTER TABLE Profiles ADD COLUMN BankMax text;
ALTER TABLE Profiles ADD COLUMN LaunchLimit integer;

-- One time bank per profile; ProfileID '' is the shared profile.
-- CheckpointDBID is the last MediaHistory row already taken off the balance.
-- LastDepositDay is the local date (YYYY-MM-DD) of the last daily deposit.
-- FreeFrom and FreeUntil (unix seconds, 0 for none) bound the latest day
-- waiver: play inside it does not come off the balance.
create table PlaytimeBanks
(
    ProfileID      text    primary key,
    BalanceSec     integer not null default 0,
    CheckpointDBID integer not null default 0,
    LastDepositDay text    not null default '',
    FreeFrom       integer not null default 0,
    FreeUntil      integer not null default 0,
    UpdatedAt      integer not null
);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS PlaytimeBanks;
ALTER TABLE Profiles DROP COLUMN LaunchLimit;
ALTER TABLE Profiles DROP COLUMN BankMax;
ALTER TABLE Profiles DROP COLUMN BankDeposit;
ALTER TABLE Profiles DROP COLUMN BankEnabled;
-- +goose StatementEnd
