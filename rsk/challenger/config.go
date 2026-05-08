// Package challenger implements oprsk-challenger, a focused "game resolver"
// for permissioned dispute games on RSK.
//
// What this is NOT: it is not a port of upstream op-challenger. The full
// op-challenger runs the fault-proof game agent (bisection, Cannon, etc.)
// which only makes sense for permissionless dispute games where anyone can
// post counter-claims. RSK's MVP setup uses PermissionedDisputeGame
// (game type 1) where only the proposer can move on a game; nothing to
// "challenge".
//
// What this IS: a small lifecycle service that polls the
// DisputeGameFactory, finds permissioned games whose clock has expired, and
// calls resolveClaim(0,0) + resolve() on them so withdrawals can finalize.
// Optionally also calls claimCredit(addr) on resolved games after the
// disputeGameFinalityDelay has elapsed, to release the proposer's bond.
package challenger

import (
	"errors"
	"fmt"
	"time"

	"github.com/ethereum/go-ethereum/common"

	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	opmetrics "github.com/ethereum-optimism/optimism/op-service/metrics"
	"github.com/ethereum-optimism/optimism/op-service/oppprof"
	"github.com/ethereum-optimism/optimism/op-service/txmgr"
)

// DefaultPollInterval matches the typical RSK L1 block time. Set short enough
// that an expired game's resolve() lands within ~one block of becoming
// resolvable, but long enough not to hammer L1 during steady state.
const DefaultPollInterval = 25 * time.Second

// DefaultMaxGamesToCheck caps how many of the most recent games we sweep on
// each poll. Permissioned setups create at most one game per ProposalInterval
// (typically minutes), so 100 covers many hours of games even on aggressive
// proposal cadences. Set to 0 in CLIConfig to scan every game (expensive on
// long-running chains).
const DefaultMaxGamesToCheck = uint64(100)

// CLIConfig is the assembled configuration for oprsk-challenger. It is built
// by the cmd wrapper from CLI flags + TOML overrides + RSK defaults, then
// validated via Check before being handed to NewService.
type CLIConfig struct {
	// L1EthRpc is the RSK L1 RPC endpoint URL.
	L1EthRpc string

	// DGFAddress is the DisputeGameFactory proxy on L1 (hex string).
	DGFAddress string

	// PollInterval is how often the resolver loop sweeps the DGF for work.
	PollInterval time.Duration

	// MaxGamesToCheck caps how many of the most-recent games are inspected
	// per poll. 0 means scan all.
	MaxGamesToCheck uint64

	// ClaimBonds enables claimCredit(addr) calls on resolved games for each
	// CreditRecipients entry.
	ClaimBonds bool

	// CreditRecipients is the addresses to claim bond credit for. In the
	// permissioned setup the proposer is the only bond-locker, so this is
	// usually a single-entry list containing the proposer's address.
	CreditRecipients []common.Address

	TxMgrConfig   txmgr.CLIConfig
	LogConfig     oplog.CLIConfig
	MetricsConfig opmetrics.CLIConfig
	PprofConfig   oppprof.CLIConfig
}

// Check validates the assembled config. Mirrors the upstream Check pattern
// (proposer/batcher) so failures surface before any RPC dial happens.
func (c *CLIConfig) Check() error {
	if c.L1EthRpc == "" {
		return errors.New("L1 RPC URL is required (set --l1-rpc / l1_rpc / L1_RPC)")
	}
	if c.DGFAddress == "" {
		return errors.New("DisputeGameFactory address is required (set [challenger].dgf_address or rely on workdir auto-discovery)")
	}
	if !common.IsHexAddress(c.DGFAddress) {
		return fmt.Errorf("DGFAddress %q is not a valid hex address", c.DGFAddress)
	}
	if c.PollInterval <= 0 {
		return fmt.Errorf("PollInterval must be > 0, got %s", c.PollInterval)
	}
	if c.ClaimBonds && len(c.CreditRecipients) == 0 {
		// Not a hard error — just means there's nothing to claim. Logged
		// at startup, not here, so a misconfigured run still boots and an
		// operator can fix the config without restarting from scratch.
	}
	for i, addr := range c.CreditRecipients {
		if (addr == common.Address{}) {
			return fmt.Errorf("CreditRecipients[%d] is the zero address", i)
		}
	}
	if err := c.TxMgrConfig.Check(); err != nil {
		return fmt.Errorf("invalid txmgr config: %w", err)
	}
	return nil
}
