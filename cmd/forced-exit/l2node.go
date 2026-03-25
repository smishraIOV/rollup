package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/eth"
	"github.com/ethereum/go-ethereum/eth/catalyst"
	"github.com/ethereum/go-ethereum/eth/ethconfig"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/miner"
	"github.com/ethereum/go-ethereum/node"
	"github.com/ethereum/go-ethereum/rpc"
)

const localL2Port = 18545

// startGethFromWorkdir starts an in-process op-geth execution node from the
// chain data that lives inside the workdir. No sequencer, batcher, or proposer
// is started — the node is read-only from the caller's perspective.
//
// Returns ethclient and rpc.Client connected to the local HTTP endpoint, plus
// a stop function that must be called when done.
func startGethFromWorkdir(ctx context.Context, workdir string) (*ethclient.Client, *rpc.Client, func(), error) {
	genesisPath := filepath.Join(workdir, "genesis.json")
	genesis, err := loadGenesisFile(genesisPath)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load genesis: %w", err)
	}

	datadir := filepath.Join(workdir, "op-geth-data", "rollup-geth")
	if _, err := os.Stat(datadir); err != nil {
		return nil, nil, nil, fmt.Errorf("op-geth datadir not found at %s: %w", datadir, err)
	}

	nodeCfg := &node.Config{
		Name:        "rollup-geth-exit",
		DataDir:     datadir,
		HTTPHost:    "127.0.0.1",
		HTTPPort:    localL2Port,
		HTTPModules: []string{"eth", "debug", "net", "web3"},
		// No Engine API / JWT needed — we are not running an op-node against this.
	}

	ethCfg := &ethconfig.Config{
		Genesis:     genesis,
		NetworkId:   genesis.Config.ChainID.Uint64(),
		StateScheme: "hash",
		Miner:       miner.DefaultConfig,
	}

	stack, err := node.New(nodeCfg)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create geth node: %w", err)
	}

	backend, err := eth.New(stack, ethCfg)
	if err != nil {
		stack.Close()
		return nil, nil, nil, fmt.Errorf("create eth backend: %w", err)
	}

	// catalyst.Register is required for OP Stack geth builds.
	if err := catalyst.Register(stack, backend); err != nil {
		stack.Close()
		return nil, nil, nil, fmt.Errorf("register catalyst: %w", err)
	}

	if err := stack.Start(); err != nil {
		stack.Close()
		return nil, nil, nil, fmt.Errorf("start geth node: %w", err)
	}

	stop := func() { _ = stack.Close() }

	// Wait for the HTTP RPC to accept connections.
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", localL2Port)
	if err := waitForRPC(ctx, endpoint, 15*time.Second); err != nil {
		stop()
		return nil, nil, nil, fmt.Errorf("geth RPC did not become ready: %w", err)
	}

	l2, err := ethclient.DialContext(ctx, endpoint)
	if err != nil {
		stop()
		return nil, nil, nil, fmt.Errorf("dial local L2: %w", err)
	}

	l2RPC, err := rpc.DialContext(ctx, endpoint)
	if err != nil {
		l2.Close()
		stop()
		return nil, nil, nil, fmt.Errorf("dial local L2 RPC: %w", err)
	}

	return l2, l2RPC, stop, nil
}

func loadGenesisFile(path string) (*core.Genesis, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var g core.Genesis
	if err := json.Unmarshal(data, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

func waitForRPC(ctx context.Context, endpoint string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout after %s", timeout)
		}
		c, err := rpc.DialContext(ctx, endpoint)
		if err == nil {
			c.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
