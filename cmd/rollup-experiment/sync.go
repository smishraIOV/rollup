package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/rpc"
	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
)

// waitForRunStartConditions blocks until all enabled run start conditions are met.
// It polls batcher metrics (pending_blocks) and/or op-node sync status (safe_lag)
// until the values drop below the configured thresholds.
//
// If PauseSequencer is enabled, the sequencer is stopped at the start and restarted
// when conditions are met. This prevents new blocks from being added while draining.
//
// If FlushBatcher is enabled, admin_flushBatcher is called periodically to force
// the batcher to post pending data immediately.
func waitForRunStartConditions(ctx context.Context, logger *slog.Logger, target TargetConfig, cond ResolvedRunStartConditions) error {
	if !cond.HasConditions() {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, cond.Timeout)
	defer cancel()

	// Stop sequencer if configured (prevents new blocks during drain)
	var unsafeHeadHash string
	if cond.PauseSequencer && target.NodeRPC != "" {
		hash, err := stopSequencer(ctx, target.NodeRPC)
		if err != nil {
			logger.Warn("Failed to stop sequencer", "err", err)
		} else {
			unsafeHeadHash = hash
			logger.Info("Sequencer paused for drain", "unsafe_head", hash)
			defer func() {
				if unsafeHeadHash != "" {
					if err := startSequencer(context.Background(), target.NodeRPC, unsafeHeadHash); err != nil {
						logger.Error("Failed to restart sequencer", "err", err)
					} else {
						logger.Info("Sequencer resumed")
					}
				}
			}()
		}
	}

	// Initial flush if configured
	batcherRPC := target.BatcherRPCURL
	if batcherRPC == "" {
		batcherRPC = "http://127.0.0.1:8548"
	}
	if cond.FlushBatcher {
		if err := flushBatcher(ctx, batcherRPC); err != nil {
			logger.Debug("Failed to flush batcher", "err", err)
		} else {
			logger.Info("Batcher flush initiated")
		}
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	logTicker := time.NewTicker(10 * time.Second)
	defer logTicker.Stop()

	flushTicker := time.NewTicker(30 * time.Second)
	defer flushTicker.Stop()

	logger.Info("Waiting for run start conditions",
		"pending_blocks_target", formatThreshold(cond.PendingBlocks, cond.PendingBlocksAny),
		"safe_lag_target", formatThreshold(cond.SafeLag, cond.SafeLagAny),
		"timeout", cond.Timeout,
		"pause_sequencer", cond.PauseSequencer,
		"flush_batcher", cond.FlushBatcher,
	)

	for {
		pendingOK := cond.PendingBlocksAny
		safeLagOK := cond.SafeLagAny

		var pendingBlocks, safeLag int

		if !cond.PendingBlocksAny && target.BatcherMetricsURL != "" {
			pb, err := getBatcherPendingBlocks(ctx, target.BatcherMetricsURL)
			if err != nil {
				logger.Debug("Failed to get batcher pending blocks", "err", err)
			} else {
				pendingBlocks = pb
				pendingOK = pb <= cond.PendingBlocks
			}
		}

		if !cond.SafeLagAny && target.NodeRPC != "" {
			lag, err := getSafeHeadLag(ctx, target.NodeRPC)
			if err != nil {
				logger.Debug("Failed to get safe head lag", "err", err)
			} else {
				safeLag = lag
				safeLagOK = lag <= cond.SafeLag
			}
		}

		if pendingOK && safeLagOK {
			logger.Info("Run start conditions met",
				"pending_blocks", pendingBlocks,
				"safe_lag", safeLag,
			)
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("timeout waiting for run start conditions: pending_blocks=%d (target=%s), safe_lag=%d (target=%s)",
				pendingBlocks, formatThreshold(cond.PendingBlocks, cond.PendingBlocksAny),
				safeLag, formatThreshold(cond.SafeLag, cond.SafeLagAny))
		case <-flushTicker.C:
			if cond.FlushBatcher {
				if err := flushBatcher(ctx, batcherRPC); err != nil {
					logger.Debug("Failed to flush batcher", "err", err)
				}
			}
		case <-logTicker.C:
			logger.Info("Waiting for run start conditions...",
				"pending_blocks", pendingBlocks,
				"pending_blocks_ok", pendingOK,
				"safe_lag", safeLag,
				"safe_lag_ok", safeLagOK,
			)
		case <-ticker.C:
		}
	}
}

// formatThreshold returns a human-readable string for a threshold value.
func formatThreshold(value int, disabled bool) string {
	if disabled {
		return "any"
	}
	return fmt.Sprintf("<=%d", value)
}

// getBatcherPendingBlocks fetches pending_blocks_count from batcher Prometheus metrics.
func getBatcherPendingBlocks(ctx context.Context, metricsURL string) (int, error) {
	result, err := monitor.ScrapePrometheus(ctx, metricsURL)
	if err != nil {
		return 0, fmt.Errorf("scrape batcher metrics: %w", err)
	}

	pendingBlocks, ok := result.Get("pending_blocks_count")
	if !ok {
		return 0, fmt.Errorf("pending_blocks_count metric not found")
	}

	return int(pendingBlocks), nil
}

// syncStatusResult holds the relevant fields from optimism_syncStatus response.
type syncStatusResult struct {
	UnsafeL2 struct {
		Number uint64 `json:"number"`
	} `json:"unsafe_l2"`
	SafeL2 struct {
		Number uint64 `json:"number"`
	} `json:"safe_l2"`
}

// getSafeHeadLag fetches the gap between unsafe and safe L2 heads from op-node.
func getSafeHeadLag(ctx context.Context, nodeRPC string) (int, error) {
	client, err := rpc.DialContext(ctx, nodeRPC)
	if err != nil {
		return 0, fmt.Errorf("dial op-node: %w", err)
	}
	defer client.Close()

	var raw json.RawMessage
	err = client.CallContext(ctx, &raw, "optimism_syncStatus")
	if err != nil {
		return 0, fmt.Errorf("call optimism_syncStatus: %w", err)
	}

	var status syncStatusResult
	if err := json.Unmarshal(raw, &status); err != nil {
		return 0, fmt.Errorf("parse syncStatus: %w", err)
	}

	lag := 0
	if status.UnsafeL2.Number > status.SafeL2.Number {
		lag = int(status.UnsafeL2.Number - status.SafeL2.Number)
	}

	return lag, nil
}

// stopSequencer calls admin_stopSequencer on the op-node to pause block production.
// Returns the unsafe head hash needed to restart the sequencer.
func stopSequencer(ctx context.Context, nodeRPC string) (string, error) {
	client, err := rpc.DialContext(ctx, nodeRPC)
	if err != nil {
		return "", fmt.Errorf("dial op-node: %w", err)
	}
	defer client.Close()

	var hash string
	err = client.CallContext(ctx, &hash, "admin_stopSequencer")
	if err != nil {
		return "", fmt.Errorf("call admin_stopSequencer: %w", err)
	}

	return hash, nil
}

// startSequencer calls admin_startSequencer on the op-node to resume block production.
// The unsafeHeadHash should be the value returned by stopSequencer.
func startSequencer(ctx context.Context, nodeRPC string, unsafeHeadHash string) error {
	client, err := rpc.DialContext(ctx, nodeRPC)
	if err != nil {
		return fmt.Errorf("dial op-node: %w", err)
	}
	defer client.Close()

	err = client.CallContext(ctx, nil, "admin_startSequencer", unsafeHeadHash)
	if err != nil {
		return fmt.Errorf("call admin_startSequencer: %w", err)
	}

	return nil
}

// flushBatcher calls admin_flushBatcher on the batcher to force immediate posting.
func flushBatcher(ctx context.Context, batcherRPCURL string) error {
	reqBody := `{"jsonrpc":"2.0","method":"admin_flushBatcher","params":[],"id":1}`
	req, err := http.NewRequestWithContext(ctx, "POST", batcherRPCURL, strings.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, body)
	}

	var rpcResp struct {
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &rpcResp); err == nil && rpcResp.Error != nil {
		return fmt.Errorf("%s (code %d)", rpcResp.Error.Message, rpcResp.Error.Code)
	}

	return nil
}
