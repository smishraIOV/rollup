package challenger

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"

	"github.com/ethereum-optimism/optimism/packages/contracts-bedrock/snapshots"
)

// GameStatus mirrors the on-chain enum:
//
//	0 IN_PROGRESS  – game has not yet been resolved
//	1 CHALLENGER_WINS – the root claim is invalid
//	2 DEFENDER_WINS – the root claim is valid (this is the "happy path"
//	                  for permissioned games where the proposer is the only
//	                  mover and their root claim defaults to valid once the
//	                  clock expires).
type GameStatus uint8

const (
	GameStatusInProgress      GameStatus = 0
	GameStatusChallengerWins  GameStatus = 1
	GameStatusDefenderWins    GameStatus = 2
)

func (s GameStatus) String() string {
	switch s {
	case GameStatusInProgress:
		return "IN_PROGRESS"
	case GameStatusChallengerWins:
		return "CHALLENGER_WINS"
	case GameStatusDefenderWins:
		return "DEFENDER_WINS"
	default:
		return fmt.Sprintf("unknown(%d)", uint8(s))
	}
}

// caller is the minimal subset of bind.ContractCaller / ethclient we need for
// view calls. Splitting it out keeps the driver mockable.
type caller interface {
	CallContract(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error)
}

// dgfBindings wraps the DisputeGameFactory ABI for the two read-only methods
// we use: gameCount() and gameAtIndex(uint256).
type dgfBindings struct {
	abi  *abi.ABI
	addr common.Address
}

func newDGFBindings(addr common.Address) *dgfBindings {
	return &dgfBindings{abi: snapshots.LoadDisputeGameFactoryABI(), addr: addr}
}

func (b *dgfBindings) gameCount(ctx context.Context, c caller) (uint64, error) {
	out, err := b.callView(ctx, c, "gameCount")
	if err != nil {
		return 0, err
	}
	v, ok := out[0].(*big.Int)
	if !ok {
		return 0, fmt.Errorf("gameCount: unexpected return type %T", out[0])
	}
	return v.Uint64(), nil
}

// gameAtIndex returns (gameType, timestamp, proxy) for the game at the given
// index in the factory's append-only list.
func (b *dgfBindings) gameAtIndex(ctx context.Context, c caller, idx uint64) (uint32, uint64, common.Address, error) {
	out, err := b.callView(ctx, c, "gameAtIndex", new(big.Int).SetUint64(idx))
	if err != nil {
		return 0, 0, common.Address{}, err
	}
	gt, ok1 := out[0].(uint32)
	ts, ok2 := out[1].(uint64)
	addr, ok3 := out[2].(common.Address)
	if !ok1 || !ok2 || !ok3 {
		return 0, 0, common.Address{}, fmt.Errorf("gameAtIndex(%d): unexpected return shape", idx)
	}
	return gt, ts, addr, nil
}

func (b *dgfBindings) callView(ctx context.Context, c caller, method string, args ...interface{}) ([]interface{}, error) {
	data, err := b.abi.Pack(method, args...)
	if err != nil {
		return nil, fmt.Errorf("pack %s: %w", method, err)
	}
	out, err := c.CallContract(ctx, ethereum.CallMsg{To: &b.addr, Data: data}, nil)
	if err != nil {
		return nil, fmt.Errorf("call %s: %w", method, err)
	}
	return b.abi.Unpack(method, out)
}

// gameBindings wraps the FaultDisputeGame ABI for the methods we use against
// PermissionedDisputeGame instances. PermissionedDisputeGame is a subclass
// of FaultDisputeGame on-chain and exposes the same selectors (status,
// resolveClaim, resolve, claimCredit, etc.), so loading the FaultDisputeGame
// ABI is sufficient — the snapshots package only ships a loader for the
// parent type.
type gameBindings struct {
	abi *abi.ABI
}

func newGameBindings() *gameBindings {
	return &gameBindings{abi: snapshots.LoadFaultDisputeGameABI()}
}

func (b *gameBindings) status(ctx context.Context, c caller, addr common.Address) (GameStatus, error) {
	out, err := b.callView(ctx, c, addr, "status")
	if err != nil {
		return 0, err
	}
	v, ok := out[0].(uint8)
	if !ok {
		return 0, fmt.Errorf("status: unexpected return type %T", out[0])
	}
	return GameStatus(v), nil
}

func (b *gameBindings) createdAt(ctx context.Context, c caller, addr common.Address) (uint64, error) {
	out, err := b.callView(ctx, c, addr, "createdAt")
	if err != nil {
		return 0, err
	}
	v, ok := out[0].(uint64)
	if !ok {
		return 0, fmt.Errorf("createdAt: unexpected return type %T", out[0])
	}
	return v, nil
}

func (b *gameBindings) resolvedAt(ctx context.Context, c caller, addr common.Address) (uint64, error) {
	out, err := b.callView(ctx, c, addr, "resolvedAt")
	if err != nil {
		return 0, err
	}
	v, ok := out[0].(uint64)
	if !ok {
		return 0, fmt.Errorf("resolvedAt: unexpected return type %T", out[0])
	}
	return v, nil
}

func (b *gameBindings) maxClockDuration(ctx context.Context, c caller, addr common.Address) (uint64, error) {
	out, err := b.callView(ctx, c, addr, "maxClockDuration")
	if err != nil {
		return 0, err
	}
	v, ok := out[0].(uint64)
	if !ok {
		return 0, fmt.Errorf("maxClockDuration: unexpected return type %T", out[0])
	}
	return v, nil
}

func (b *gameBindings) claimDataLen(ctx context.Context, c caller, addr common.Address) (uint64, error) {
	out, err := b.callView(ctx, c, addr, "claimDataLen")
	if err != nil {
		return 0, err
	}
	v, ok := out[0].(*big.Int)
	if !ok {
		return 0, fmt.Errorf("claimDataLen: unexpected return type %T", out[0])
	}
	return v.Uint64(), nil
}

// resolvedSubgames(idx) returns true once resolveClaim has been called for
// that subgame index. Useful both as a guard (don't re-call resolveClaim)
// and as a cheap proxy for "this claim's clock has expired" — we only call
// resolveClaim once we believe it should succeed.
func (b *gameBindings) resolvedSubgame(ctx context.Context, c caller, addr common.Address, idx uint64) (bool, error) {
	out, err := b.callView(ctx, c, addr, "resolvedSubgames", new(big.Int).SetUint64(idx))
	if err != nil {
		return false, err
	}
	v, ok := out[0].(bool)
	if !ok {
		return false, fmt.Errorf("resolvedSubgames: unexpected return type %T", out[0])
	}
	return v, nil
}

// credit(addr) returns how much WETH credit the given address can claim from
// this game's bond pool. Used as a guard before sending claimCredit txs so we
// don't spam the chain with reverting calls for already-claimed bonds.
func (b *gameBindings) credit(ctx context.Context, c caller, gameAddr, recipient common.Address) (*big.Int, error) {
	out, err := b.callView(ctx, c, gameAddr, "credit", recipient)
	if err != nil {
		return nil, err
	}
	v, ok := out[0].(*big.Int)
	if !ok {
		return nil, fmt.Errorf("credit: unexpected return type %T", out[0])
	}
	return v, nil
}

func (b *gameBindings) callView(ctx context.Context, c caller, addr common.Address, method string, args ...interface{}) ([]interface{}, error) {
	data, err := b.abi.Pack(method, args...)
	if err != nil {
		return nil, fmt.Errorf("pack %s: %w", method, err)
	}
	out, err := c.CallContract(ctx, ethereum.CallMsg{To: &addr, Data: data}, nil)
	if err != nil {
		return nil, fmt.Errorf("call %s: %w", method, err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("call %s: empty return data (likely contract revert or wrong address)", method)
	}
	return b.abi.Unpack(method, out)
}

// pack builds calldata for a state-mutating method. Used to prepare TxCandidates.
func (b *gameBindings) pack(method string, args ...interface{}) ([]byte, error) {
	data, err := b.abi.Pack(method, args...)
	if err != nil {
		return nil, fmt.Errorf("pack %s: %w", method, err)
	}
	return data, nil
}

// validateABILoaded is a startup sanity check — if the embedded JSON failed
// to parse the snapshots loaders would have panicked already, but defensive
// code here surfaces a clearer error if the go:embed contents drift in the
// future.
func validateABILoaded() error {
	dgfABI := snapshots.LoadDisputeGameFactoryABI()
	gameABI := snapshots.LoadFaultDisputeGameABI()
	if dgfABI == nil || gameABI == nil {
		return errors.New("snapshots: failed to load DGF or FaultDisputeGame ABI")
	}
	for _, m := range []string{"gameCount", "gameAtIndex"} {
		if _, ok := dgfABI.Methods[m]; !ok {
			return fmt.Errorf("DGF ABI missing %s", m)
		}
	}
	for _, m := range []string{"status", "createdAt", "resolvedAt", "maxClockDuration", "claimDataLen", "resolvedSubgames", "resolve", "resolveClaim", "claimCredit", "credit"} {
		if _, ok := gameABI.Methods[m]; !ok {
			return fmt.Errorf("FaultDisputeGame ABI missing %s", m)
		}
	}
	return nil
}

