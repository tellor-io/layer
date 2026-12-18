package types

// DONTCOVER

import (
	sdkerrors "cosmossdk.io/errors"
)

// x/dispute module sentinel errors
var (
	INSUFFICIENT_BALANCE           = sdkerrors.Register(ModuleName, 2, "insufficient balance")
	ErrDisputeDoesNotExist         = sdkerrors.Register(ModuleName, 3, "dispute not found")
	ErrDisputeTimeExpired          = sdkerrors.Register(ModuleName, 4, "dispute time expired")
	ErrDisputeFeeAlreadyMet        = sdkerrors.Register(ModuleName, 5, "dispute fee already met")
	ErrDisputeNotInVotingState     = sdkerrors.Register(ModuleName, 6, "dispute not in voting state")
	ErrVoterHasAlreadyVoted        = sdkerrors.Register(ModuleName, 7, "voter has already voted")
	ErrVoteDoesNotExist            = sdkerrors.Register(ModuleName, 8, "vote does not exist")
	ErrVotingPeriodEnded           = sdkerrors.Register(ModuleName, 9, "voting period ended")
	ErrMinimumTRBrequired          = sdkerrors.Register(ModuleName, 10, "Minimum fee amount is 1 TRB")
	ErrInvalidFeeDenom             = sdkerrors.Register(ModuleName, 11, "invalid fee denom")
	ErrInvalidDisputeCategory      = sdkerrors.Register(ModuleName, 12, "invalid dispute category")
	ErrInvalidSigner               = sdkerrors.Register(ModuleName, 13, "expected teamaccount as only signer for updateTeam message")
	ErrNoQuorumStillVoting         = sdkerrors.Register(ModuleName, 14, "vote period not ended and quorum not reached")
	ErrSelfDisputeFromBond         = sdkerrors.Register(ModuleName, 15, "proposer cannot pay from their bond when creating a dispute on themselves")
	ErrDisputedReportDoesNotExist  = sdkerrors.Register(ModuleName, 16, "the report passed into the dispute does not exist")
	ErrInvalidVoteChoice           = sdkerrors.Register(ModuleName, 17, "invalid vote choice")
	ErrVoteCountUnderflow          = sdkerrors.Register(ModuleName, 18, "vote count underflow")
	ErrVoteCountOverflow           = sdkerrors.Register(ModuleName, 19, "vote count overflow")
	ErrWarningAggregateEvidence    = sdkerrors.Register(ModuleName, 20, "warning disputes cannot add aggregate reports as evidence")
	ErrMinorAggregateEvidenceLimit = sdkerrors.Register(ModuleName, 21, "minor disputes can flag at most one aggregate report")
	ErrEvidenceReportDoesNotExist  = sdkerrors.Register(ModuleName, 22, "evidence report does not exist")
	ErrDisputeFeeNotPaid           = sdkerrors.Register(ModuleName, 23, "evidence can only be added once the dispute fee is fully paid")
	ErrContributionBelowMinimum    = sdkerrors.Register(ModuleName, 24, "new round-one payer contribution below minimum")
	ErrUnclaimedStakeFeeRefund     = sdkerrors.Register(ModuleName, 25, "claim the fee refund from the expired dispute before paying from stake again")
	ErrVotingNotStarted            = sdkerrors.Register(ModuleName, 26, "voting not started")
)
