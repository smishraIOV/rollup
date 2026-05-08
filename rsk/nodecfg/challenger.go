package nodecfg

import (
	"time"

	rsktxmgr "github.com/jurajpiar/rollup/rsk/txmgr"

	optxmgr "github.com/ethereum-optimism/optimism/op-service/txmgr"
)

// ChallengerTxMgr returns a txmgr.CLIConfig with the RSK overrides used by
// oprsk-challenger. Same shape as ProposerTxMgr; kept separate so the two
// can drift independently (the challenger sends rarer txs and may want a
// longer poll interval / larger backoff in future).
func ChallengerTxMgr(l1RPC, privateKey string) optxmgr.CLIConfig {
	return optxmgr.CLIConfig{
		L1RPCURL:                   l1RPC,
		PrivateKey:                 privateKey,
		NumConfirmations:           1,
		SafeAbortNonceTooLowCount:  3,
		FeeLimitMultiplier:         5,
		FeeLimitThresholdGwei:      100.0,
		MinTipCapGwei:              0,
		MinBaseFeeGwei:             0,
		RebroadcastInterval:        35 * time.Second,
		ResubmissionTimeout:        90 * time.Second,
		NetworkTimeout:             25 * time.Second,
		RetryInterval:              5 * time.Second,
		MaxRetries:                 10,
		TxSendTimeout:              0,
		TxNotInMempoolTimeout:      3 * time.Minute,
		ReceiptQueryInterval:       5 * time.Second,
		GasPriceEstimatorFn:        rsktxmgr.DefaultGasPriceEstimator(),
		UseLegacyTx:                true,
		AlreadyPublishedCustomErrs: rsktxmgr.AlreadyPublishedErrs,
		WrapBackend:                rsktxmgr.WrapRateLimit(2, 10),
		PrepareBackoff:             rsktxmgr.RevertAwareBackoff(rsktxmgr.DefaultRSKL1BlockTime),
	}
}

// ApplyChallengerTxMgrRSK patches the function-typed and RSK-must-be-set
// fields on a TxMgr CLIConfig built outside of this helper. Used when the
// challenger CLI assembles its TxMgrConfig from a TOML file before handing
// it to txmgr.NewSimpleTxManager.
func ApplyChallengerTxMgrRSK(cfg *optxmgr.CLIConfig) {
	applyRSKToTxMgr(cfg)
}
