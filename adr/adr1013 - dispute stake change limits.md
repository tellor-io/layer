# ADR 1013: Dispute stake-change limits

## Authors

Dispute and bridge design discussion, 2026-12-02.

## Changelog

- 2026-12-02: initial plan

## Context

The Ethereum token bridge accepts a validator-set update only when at least two-thirds of the validator set stored in the contract signs it. Those signatures are collected on Layer from the previous bridge checkpoint and stored for relay. A single block that removes more than one-third of that checkpoint's power can drop the previous signers out of the active set before they sign, and the bridge then needs a guardian reset.

Cosmos SDK slashing stays at 1% downtime and 5% double-sign and is left alone. The paths that can move much more stake in one block are dispute paths, and both bypass the ante handler because they call the staking keeper directly:

- Paying a dispute fee from bond unbonds the payer's stake inside the transaction (`FeefromReporterStake`).
- Fully paying a dispute fee unbonds the accused reporter immediately (`SlashAndJailReporter` → `EscrowReporterStake`). A major dispute is 100% of the report's power. Several of those in one block can exceed one-third of the checkpoint.

User delegate and undelegate messages are already capped at 5% of total bonded stake inside a twelve-hour window. This plan adds a per-block cap for the two dispute paths and spreads any larger move across later blocks. Relaying a checkpoint every block is acceptable. A checkpoint that cannot be signed is not.

## Decision

### Shared 10% block budget

From-bond dispute fees and dispute slashing keep their own counters, and together they must not remove more than 10% of stake in one block.

- **Fee sub-cap.** From-bond fee payments in a block may unbond at most 5% of total bonded stake at the start of that block. Every payer in the block shares that 5%.
- **Combined cap.** Tokens actually taken for from-bond fees this block, plus tokens actually taken for dispute slashes this block, must stay at or under 10% of the latest bridge validator checkpoint's total stake. The slash uses whatever room the fees have left. A block that already took the full 5% fee budget has 5% left for slashing. A block with no from-bond fees can slash the full 10%.
- The 10% denominator is the checkpoint total snapshotted at begin block: the sum of powers in the saved bridge validator set, converted with `PowerReduction`. `PowerThreshold` is `total * 2 / 3` after integer division and is not used to recover the total.
- The 5% denominator is `TotalBondedTokens` at begin block.
- User unbonds stay under the existing twelve-hour 5% ante rule. Cosmos SDK slashing is unchanged. Neither is subtracted from this 10% pair.

Fees are applied before slash slices in the end blocker, so the slash sees the fees already counted. A from-bond payment during a transaction checks both caps before any slash has run that block.

A fee larger than the room left in the block is taken up to that room. The rest is an obligation. The dispute stays in prevote until the collected fee equals the slash amount, which is the same gate a partially paid fee uses today. The end blocker pulls later slices, each block limited by a fresh 5% fee cap and by that block's remaining combined room. Only coins that arrive count toward `FeeTotal`. If the one-day prevote deadline passes first, coins already collected stay refundable through the existing failed-dispute path.

Later-round fees paid from bond use the same 5% slice and the same combined cap. A later round does not open until its fee has actually been collected.

### Block-start snapshot

`App.BeginBlocker` writes one item into the dispute store before `app.mm.BeginBlock`. The app already holds `StakingKeeper`, `BridgeKeeper`, and `DisputeKeeper`, so the dispute keeper does not need a bridge dependency.

```
BlockStakeBudget
  BondedTokens      // TotalBondedTokens at begin block
  CheckpointTokens  // saved bridge valset power, converted to stake
  FeeUsed           // from-bond tokens taken this block
  SlashUsed         // dispute slash tokens taken this block
```

`FeeUsed` and `SlashUsed` start at zero each block. The fee path and the slash path increment them as tokens are actually taken. The item is a single key overwritten every block. Genesis may export it; import may ignore it, because the next begin blocker overwrites it. Keeper tests that call the fee or slash path directly set the item themselves.

Mint is not involved. The snapshot has to exist before the slashing and evidence begin blockers only so the baseline is stable for the whole block. The dispute end blocker and the dispute message server read it from the dispute keeper.

### Slash progress record

When the dispute fee is fully paid, the slash amount is measured the way `EscrowReporterStake` walks sources today: the report snapshot's delegations, then redelegation destinations, then unbonding entries. That measurement does not unbond. `adjustDisputeFeeToCollectedSlash` still rewrites the dispute down to the amount that can actually be taken, including the case where an earlier dispute or slash already reduced the stake.

The payment then creates one slash record and sets the slashed amount to zero:

```
SlashProgress
  dispute id
  reporter
  selectors from the report snapshot
  amount to slash
  amount slashed        // 0 at creation
```

Jail, flagging the aggregate, opening the vote, and starting the vote window stay in that same transaction. They do not wait for the unbond.

Any later slash measurement, in the same block or a later one, loads open records for that reporter or for any selector on the new report and subtracts each record's unslashed remainder (`amount to slash - amount slashed`). The same tokens are not counted twice. A record from an earlier block still counts until `amount slashed` catches `amount to slash`. Per-selector amounts are kept on the record so two reporters who share a selector each give that selector's stake up only once.

The end blocker walks open slash records, oldest dispute id first, and unbonds with the existing chase: delegation, redelegation path, then `deductUnbondingDelegation`. It stops when `SlashUsed` would pass the room left under the combined 10%, or after 1,000 disputes in that block. Each slice increments `amount slashed` and `SlashUsed`. A major dispute that uses the whole block's room leaves the next dispute for the next block. That delay is accepted.

A second `MsgProposeDispute` for the same report and the same category does not open a second dispute. `ProposeDispute` looks up `GetDisputeByReporter`, whose key is the reporter plus the hash of the report and the category. While that dispute is prevote or voting, `AddDisputeRound` rejects the message because the status is not `Unresolved`. A different category, or a different report from the same reporter, is a separate dispute. Those are the cases the slash record covers.

No ante change and no share lock. Selectors can still undelegate or redelegate. The unbonding period is 21 days. The dispute window becomes 14 days, so stake unbonded at report time still has 7 days before that entry can mature when the report stops being disputable. The prevote can use one more day, which leaves 6 days at fee-payment time if the dispute is opened on the last eligible day. The slash drip finishes in a handful of blocks at 10% per block, inside that window. Tokens that move into an unbonding entry after the amount is fixed are taken from that entry. There is no path for the report's stake to become liquid before the queued slash can reach it.

### Execution waits for the slash

`TallyVote` still sets `PendingExecution` when a majority is reached or the vote period ends. `CheckClosedDisputesForExecution` still calls `ExecuteVote` for disputes past `DisputeEndTime` or already `Resolved`, with one added check: if that dispute's slash record has `amount slashed` below `amount to slash`, leave `PendingExecution` set and skip it.

The drip runs in the end blocker and execution runs in the next begin blocker, so execution sees a slash that finished at the end of the previous block. Early execution still happens. It waits that extra block, or a couple of blocks when the last slices are spread out.

If the dispute resolves against the reporter or invalid before the slash finishes, the unslashed remainder is dropped from the record so later measurements stop reserving it, and `ExecuteVote` returns only what was actually escrowed. A support result leaves the record in place until `amount slashed` equals `amount to slash`, and execution waits for that.

### Dispute window

A report can be disputed for 14 days instead of 21. The two checks are `ProposeDispute` (`disputed report must be less than 21 days old`) and `AddEvidence` (additional evidence must be less than 21 days old). Unbonding time, the reporter-switch cooldown, and tip unlocks stay 21 days.

`TestStakeSnapshotRetentionCoversSlowestDispute` counts 21 days to open a dispute, 1 day to fund it, and five rounds of 3 days. The 21 in that test becomes 14. `StakeSnapshotRetention` stays 60 days.

## Block order

1. `App.BeginBlocker` writes `BlockStakeBudget` with both totals and both used-counters at zero.
2. Module begin blockers run. Dispute execution skips any dispute whose slash record is unfinished. Cosmos slashing is unchanged.
3. Transactions. A from-bond fee takes `min(requested, 5% fee room, combined 10% room)`. Completing a fee measures the slash, adjusts the fee, writes `SlashProgress` with `amount slashed = 0`, and jails, flags, and opens voting.
4. Dispute end blocker. Fee obligations drip first, under the 5% fee cap and the combined cap. Slash records then drip under the room left in the combined cap, up to 1,000 disputes. `amount slashed` and `SlashUsed` update as tokens move.
5. Bridge end blocker. `CompareAndSetBridgeValidators` sees the post-slash stake. A move of about 5% or more refreshes the checkpoint. The previous validator set signs that checkpoint on this block's vote extension, and the next block's pre-blocker stores the signatures for relay.

Staking's end blocker runs before the dispute end blocker, so the CometBFT validator update for the slash lands the following block. The checkpoint block is still signed by the pre-update set.

## Scope

- Dispute keeper: `BlockStakeBudget`, `SlashProgress`, fee obligations that span blocks, the end-blocker drip, the execution gate, and the split of jail and flag from the unbond. `SlashAndJailReporter` no longer unbonds inside the fee transaction.
- Dispute measurement: read-only walk of the current escrow sources, minus open slash remainders, then the existing fee adjustment.
- Reporter keeper: escrow that can append to `DisputedDelegationAmounts` across blocks and can stop at a caller-supplied limit.
- App begin blocker: one write of the two totals into the dispute store.
- Dispute window constants and the snapshot-retention test.
- Proto, genesis, and a consensus-version bump. The dispute module is at consensus version 1.
- Tests that currently expect the full unbond inside the fee transaction, including keeper tests, `dispute_fee_adjust`, the dispute begin-blocker tests, and the e2e dispute flows.

Not in this change: the ante handler, the mint module, the Ethereum bridge contract, the 5% checkpoint refresh rule, the twelve-hour 5% user stake rule, and the 21-day unbonding period.

## Notes

The cap is on total stake, not on each checkpoint validator. A same-block delegation can offset the net bonded total while stake still leaves a checkpoint validator. The paired limits are what keep a block inside the bridge's signing margin: at most 10% from fees and slashing together, and at most 5% from user stake messages inside the twelve-hour window. A block that uses the whole dispute budget still leaves about 90% of the checkpoint able to sign.

The saved signatures let a relay post each checkpoint in order after the fact. Consecutive blocks that each move about 5% are the case this plan prefers.
