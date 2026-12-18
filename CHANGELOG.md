<!--
Usage:

Change log entries are to be added to the Unreleased section under the
appropriate stanza (see below). Each entry is required to include a tag and
the Github issue reference in the following format:

* (<tag>) \#<issue-number> message

The tag should consist of where the change is being made ex. (x/staking), (store)
The issue numbers will later be link-ified during the release process so you do
not have to worry about including a link manually, but you can if you wish.

Types of changes (Stanzas):

"Features" for new features.
"Improvements" for changes in existing functionality.
"Deprecated" for soon-to-be removed features.
"Bug Fixes" for any bug fixes.
"Client Breaking" for breaking CLIs, Protobuf, gRPC and REST routes used by end-users/reporters.
"API Breaking" for breaking exported APIs.
"State Machine Breaking" for any changes that result in a different AppState given same genesisState and txList.
Ref: https://keepachangelog.com/en/1.0.0/ and https://github.com/cosmos/cosmos-sdk/blob/main/CHANGELOG.md
-->

# Changelog

## [Unreleased]

### State Machine Breaking

* (x/reporter) Append a corrected stake snapshot at the v6.2.1 upgrade height for each reporter whose newest stored stake still lists a selector it should not, and flag each corrected reporter so the next report recalculates live stake. Reporter consensus version 2. Disputes opened before the upgrade keep the snapshot they already read.
* (x/oracle) Persist the live cycle-list query data so `GetCurrentQueryInCycleList` no longer indexes `GetCyclelist()[Peek()]`. Oracle consensus version 6 backfills prefix 47. Fixes halt after `MsgUpdateCyclelist` shrinks the list (v6.1.8).
* (x/oracle) Remove `MsgBatchSubmitValue`, `SubmitValueItem`, and `MsgUpdateMaxBatchSize`. Oracle consensus version 5 deletes leftover `MaxBatchSize` store bytes. Reporters submit values with `MsgSubmitValue` only (v6.1.7).

### Client Breaking

* (x/oracle) Remove the `batch-submit-value` CLI/gRPC method. After v6.1.7, batch-submit txs are unknown messages.

<!-- ### Features

### Improvements

### Deprecated

### Bug Fixes

### Client Breaking

### API Breaking

### State Machine Breaking -->