package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/ethereum/go-ethereum/rpc"
	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
)

// waitForRunStartConditions blocks until all enabled run start conditions are met.
// It polls batcher metrics (pending_blocks) and/or op-node sync status (safe_lag)
// until the values drop below the configured thresholds.
func waitForRunStartConditions(ctx context.Context, logger *slog.Logger, target TargetConfig, cond ResolvedRunStartConditions) error {
	if !cond.HasConditions() {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, cond.Timeout)
	defer cancel()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	logTicker := time.NewTicker(10 * time.Second)
	defer logTicker.Stop()

	logger.Info("Waiting for run start conditions",
		"pending_blocks_target", formatThreshold(cond.PendingBlocks, cond.PendingBlocksAny),
		"safe_lag_target", formatThreshold(cond.SafeLag, cond.SafeLagAny),
		"timeout", cond.Timeout,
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
