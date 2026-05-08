package challenger

import (
	"context"
	"fmt"
	"math/big"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-service/txmgr"
)

// expectedGameType is PermissionedDisputeGame. Other game types (e.g.
// FaultDisputeGame, type 0) are skipped because the resolution flow,
// bond mechanics, and required movers all differ. RSK's MVP only deploys
// type 1 so this is safe; revisit when game type 0 (or super game types)
// are part of the deployment.
const expectedGameType uint32 = 1

// driver is the polling/resolution loop. It is owned by Service and runs in
// a single goroutine started by Service.Start.
type driver struct {
	log     log.Logger
	cfg     *CLIConfig
	l1      *ethclient.Client
	txmgr   txmgr.TxManager
	dgf     *dgfBindings
	game    *gameBindings
	signer  common.Address
	stopped atomic.Bool

	cancel context.CancelFunc
	done   chan struct{}
}

func newDriver(l log.Logger, cfg *CLIConfig, l1 *ethclient.Client, tm txmgr.TxManager) (*driver, error) {
	if err := validateABILoaded(); err != nil {
		return nil, err
	}
	dgfAddr := common.HexToAddress(cfg.DGFAddress)
	return &driver{
		log:    l,
		cfg:    cfg,
		l1:     l1,
		txmgr:  tm,
		dgf:    newDGFBindings(dgfAddr),
		game:   newGameBindings(),
		signer: tm.From(),
		done:   make(chan struct{}),
	}, nil
}

// Start spawns the polling goroutine. It returns immediately; errors during
// each iteration are logged and swallowed so a transient L1 outage doesn't
// kill the service.
func (d *driver) Start(ctx context.Context) {
	ctx, d.cancel = context.WithCancel(ctx)

	go func() {
		defer close(d.done)
		d.log.Info("Challenger started",
			"signer", d.signer,
			"dgf", d.dgf.addr,
			"poll_interval", d.cfg.PollInterval,
			"max_games_to_check", d.cfg.MaxGamesToCheck,
			"claim_bonds", d.cfg.ClaimBonds,
			"credit_recipients", d.cfg.CreditRecipients,
		)

		// Run once immediately so a freshly-started challenger picks up any
		// already-expired games without waiting a full poll interval.
		d.runOnce(ctx)

		t := time.NewTicker(d.cfg.PollInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				d.runOnce(ctx)
			}
		}
	}()
}

// Stop signals the loop to exit and waits for the goroutine to finish.
// Safe to call multiple times; subsequent calls are no-ops.
func (d *driver) Stop(ctx context.Context) error {
	if !d.stopped.CompareAndSwap(false, true) {
		return nil
	}
	if d.cancel != nil {
		d.cancel()
	}
	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// runOnce performs a single sweep. Each step has its own bounded deadline to
// keep a slow L1 RPC from stalling the whole loop.
func (d *driver) runOnce(ctx context.Context) {
	sweepCtx, cancel := context.WithTimeout(ctx, d.cfg.PollInterval+30*time.Second)
	defer cancel()

	count, err := d.dgf.gameCount(sweepCtx, d.l1)
	if err != nil {
		d.log.Warn("Failed to read DGF gameCount", "err", err)
		return
	}
	if count == 0 {
		d.log.Debug("No games yet")
		return
	}

	from := uint64(0)
	if d.cfg.MaxGamesToCheck > 0 && count > d.cfg.MaxGamesToCheck {
		from = count - d.cfg.MaxGamesToCheck
	}
	d.log.Debug("Sweeping games", "from", from, "to_exclusive", count)

	for idx := from; idx < count; idx++ {
		if sweepCtx.Err() != nil {
			return
		}
		if err := d.processGame(sweepCtx, idx); err != nil {
			d.log.Warn("processGame failed", "idx", idx, "err", err)
			// keep going; the next sweep will retry
		}
	}
}

// processGame inspects a single game by index and, depending on its state,
// either resolves expired claims, calls resolve(), or claims bonds.
func (d *driver) processGame(ctx context.Context, idx uint64) error {
	gt, _, gameAddr, err := d.dgf.gameAtIndex(ctx, d.l1, idx)
	if err != nil {
		return fmt.Errorf("gameAtIndex(%d): %w", idx, err)
	}
	if gt != expectedGameType {
		d.log.Debug("Skipping non-permissioned game", "idx", idx, "game", gameAddr, "game_type", gt)
		return nil
	}

	status, err := d.game.status(ctx, d.l1, gameAddr)
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}

	switch status {
	case GameStatusInProgress:
		return d.tryResolve(ctx, idx, gameAddr)
	case GameStatusDefenderWins, GameStatusChallengerWins:
		if d.cfg.ClaimBonds {
			return d.tryClaimBonds(ctx, idx, gameAddr)
		}
		return nil
	default:
		d.log.Warn("Unknown game status", "idx", idx, "game", gameAddr, "status", status)
		return nil
	}
}

// tryResolve calls resolveClaim for each unresolved subgame whose clock has
// expired, then resolve() once all subgames are done.
//
// In a permissioned setup with only the proposer's root claim there's exactly
// one subgame (idx 0), but the loop is written defensively for future-proofing
// against permissionless setups or upgrade paths that introduce moves.
func (d *driver) tryResolve(ctx context.Context, gameIdx uint64, gameAddr common.Address) error {
	createdAt, err := d.game.createdAt(ctx, d.l1, gameAddr)
	if err != nil {
		return fmt.Errorf("createdAt: %w", err)
	}
	maxClock, err := d.game.maxClockDuration(ctx, d.l1, gameAddr)
	if err != nil {
		return fmt.Errorf("maxClockDuration: %w", err)
	}
	now := uint64(time.Now().Unix())
	if now < createdAt+maxClock {
		d.log.Debug("Game clock not yet expired",
			"idx", gameIdx, "game", gameAddr,
			"created_at", createdAt, "max_clock", maxClock,
			"elapsed", now-createdAt, "remaining", (createdAt+maxClock)-now,
		)
		return nil
	}

	nClaims, err := d.game.claimDataLen(ctx, d.l1, gameAddr)
	if err != nil {
		return fmt.Errorf("claimDataLen: %w", err)
	}
	d.log.Info("Resolving expired game", "idx", gameIdx, "game", gameAddr, "claims", nClaims)

	// Iterate in reverse: a child must be resolved before its parent. For a
	// single-claim permissioned game (nClaims == 1) we just hit idx 0; for
	// multi-claim trees the leaves come last and need to go first.
	for i := nClaims; i > 0; i-- {
		subIdx := i - 1
		resolved, err := d.game.resolvedSubgame(ctx, d.l1, gameAddr, subIdx)
		if err != nil {
			return fmt.Errorf("resolvedSubgames(%d): %w", subIdx, err)
		}
		if resolved {
			continue
		}
		if err := d.sendResolveClaim(ctx, gameAddr, subIdx); err != nil {
			return fmt.Errorf("resolveClaim(%d): %w", subIdx, err)
		}
	}

	// Final resolve() seals the game's status. Static-call first so a
	// not-yet-resolvable error (one of the subgame timers hasn't actually
	// expired despite our above checks, e.g. clock extensions) doesn't waste
	// gas on an on-chain revert.
	resolveData, err := d.game.pack("resolve")
	if err != nil {
		return err
	}
	if _, err := d.l1.CallContract(ctx, ethereum.CallMsg{From: d.signer, To: &gameAddr, Data: resolveData}, nil); err != nil {
		d.log.Info("resolve() not yet callable, will retry",
			"idx", gameIdx, "game", gameAddr, "err", err)
		return nil
	}
	receipt, err := d.txmgr.Send(ctx, txmgr.TxCandidate{To: &gameAddr, TxData: resolveData})
	if err != nil {
		return fmt.Errorf("send resolve: %w", err)
	}
	d.log.Info("Game resolved", "idx", gameIdx, "game", gameAddr, "tx", receipt.TxHash, "block", receipt.BlockNumber)
	return nil
}

// sendResolveClaim sends resolveClaim(subIdx, 0). The second arg is the max
// number of children to walk (0 = unlimited); for a permissioned single-claim
// game this is irrelevant, but we forward 0 to handle multi-claim shapes.
func (d *driver) sendResolveClaim(ctx context.Context, gameAddr common.Address, subIdx uint64) error {
	data, err := d.game.pack("resolveClaim", new(big.Int).SetUint64(subIdx), big.NewInt(0))
	if err != nil {
		return err
	}
	// Static-call guard; same reasoning as in tryResolve.
	if _, err := d.l1.CallContract(ctx, ethereum.CallMsg{From: d.signer, To: &gameAddr, Data: data}, nil); err != nil {
		d.log.Info("resolveClaim not yet callable, will retry next sweep",
			"game", gameAddr, "sub_idx", subIdx, "err", err)
		return nil
	}
	receipt, err := d.txmgr.Send(ctx, txmgr.TxCandidate{To: &gameAddr, TxData: data})
	if err != nil {
		return err
	}
	d.log.Info("Subgame resolved", "game", gameAddr, "sub_idx", subIdx, "tx", receipt.TxHash)
	return nil
}

// tryClaimBonds calls claimCredit(addr) for each configured CreditRecipient
// on a resolved game. closeGame() is invoked internally by claimCredit, so
// no separate call is needed.
//
// Skipping conditions (in order):
//  1. credit(addr) returns 0 → nothing to claim, skip silently.
//  2. The same call as a static eth_call reverts (most commonly because the
//     anchor-state-registry hasn't finalized the game yet, i.e. the
//     disputeGameFinalityDelaySeconds hasn't elapsed) → log and skip; the
//     next sweep will retry.
func (d *driver) tryClaimBonds(ctx context.Context, gameIdx uint64, gameAddr common.Address) error {
	var firstErr error
	for _, recipient := range d.cfg.CreditRecipients {
		if err := d.claimOne(ctx, gameIdx, gameAddr, recipient); err != nil {
			d.log.Warn("claimCredit failed",
				"idx", gameIdx, "game", gameAddr, "recipient", recipient, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (d *driver) claimOne(ctx context.Context, gameIdx uint64, gameAddr, recipient common.Address) error {
	credit, err := d.game.credit(ctx, d.l1, gameAddr, recipient)
	if err != nil {
		return fmt.Errorf("credit: %w", err)
	}
	// credit may legitimately be 0 either because there's nothing locked
	// for this recipient or because they've already claimed. Either way:
	// nothing to do.
	if credit.Sign() == 0 {
		// First-claim path: claimCredit on a never-touched recipient has to
		// be invoked to set hasUnlockedCredit, after which credit() reflects
		// the unlocked amount. Detect this by also probing hasUnlockedCredit.
		// On REFUND mode this dance is needed; on NORMAL mode the contract
		// computes credit at claim time without prior unlock.
		// We don't have hasUnlockedCredit wired through bindings yet;
		// punt: only act when credit > 0. Operators relying on REFUND-mode
		// recovery should run with --once flag (TODO) after manual probing.
		d.log.Debug("No credit to claim", "idx", gameIdx, "game", gameAddr, "recipient", recipient)
		return nil
	}

	data, err := d.game.pack("claimCredit", recipient)
	if err != nil {
		return err
	}
	if _, err := d.l1.CallContract(ctx, ethereum.CallMsg{From: d.signer, To: &gameAddr, Data: data}, nil); err != nil {
		// Most likely cause on a permissioned game: GameNotFinalized
		// (disputeGameFinalityDelaySeconds hasn't elapsed since resolvedAt).
		d.log.Info("claimCredit not yet callable, will retry next sweep",
			"idx", gameIdx, "game", gameAddr, "recipient", recipient, "err", err)
		return nil
	}
	receipt, err := d.txmgr.Send(ctx, txmgr.TxCandidate{To: &gameAddr, TxData: data})
	if err != nil {
		return fmt.Errorf("send claimCredit: %w", err)
	}
	d.log.Info("Bond claimed",
		"idx", gameIdx, "game", gameAddr, "recipient", recipient,
		"credit_wei", credit, "tx", receipt.TxHash)
	return nil
}

