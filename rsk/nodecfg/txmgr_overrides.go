package nodecfg

import (
	rsktxmgr "github.com/jurajpiar/rollup/rsk/txmgr"

	optxmgr "github.com/ethereum-optimism/optimism/op-service/txmgr"
)

// applyRSKToTxMgr patches the txmgr fields that have no upstream CLI flag
// representation (function-typed estimator, error matchers, backend wrapper,
// retry backoff) plus those that must be forced for RSK regardless of what
// the operator passed (legacy tx, no tip, no base-fee floor).
//
// Used by ApplyBatcherRSK and ApplyProposerRSK.
//
// WrapBackend rate-limits all L1 RPC calls so testnet's ~25s block time
// doesn't get hammered by per-2s retries, and so blob-related calls (which
// either return garbage or fail on RSK) don't pile up. PrepareBackoff paces
// the prepare() retry loop at L1 block-time when the previous attempt
// failed for a reason that can only resolve with new block state (contract
// reverts) — at default 2s, the retry just races itself uselessly until
// the next L1 block.
func applyRSKToTxMgr(cfg *optxmgr.CLIConfig) {
	cfg.UseLegacyTx = true
	cfg.GasPriceEstimatorFn = rsktxmgr.DefaultGasPriceEstimator()
	cfg.AlreadyPublishedCustomErrs = rsktxmgr.AlreadyPublishedErrs
	cfg.MinTipCapGwei = 0
	cfg.MinBaseFeeGwei = 0
	cfg.WrapBackend = rsktxmgr.WrapRateLimit(2, 10)
	cfg.PrepareBackoff = rsktxmgr.RevertAwareBackoff(rsktxmgr.DefaultRSKL1BlockTime)
}
