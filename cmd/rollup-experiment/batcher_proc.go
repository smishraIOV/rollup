package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// BatcherProcess manages the lifecycle of a standalone batcher subprocess.
// It writes a temporary TOML configuration, starts the batcher binary,
// and provides clean stop/restart semantics between experiment runs.
type BatcherProcess struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	cancel   context.CancelFunc
	tmpTOML  string   // path to the temp TOML config file
	running  bool
	logger   *slog.Logger
	binPath  string   // path to the batcher binary
	logDir   string   // when non-empty, subprocess output is written here instead of stdout
	logFile  *os.File // open log file for the current run
}

// NewBatcherProcess creates a batcher process manager.
// If logDir is non-empty, subprocess stdout/stderr is redirected to a file
// inside that directory instead of the terminal (used in --live mode).
func NewBatcherProcess(logger *slog.Logger, binPath, logDir string) *BatcherProcess {
	return &BatcherProcess{
		logger:  logger,
		binPath: binPath,
		logDir:  logDir,
	}
}

// Start launches the batcher subprocess with the given configuration.
func (bp *BatcherProcess) Start(parentCtx context.Context, target TargetConfig, run BatcherRunConfig) error {
	bp.mu.Lock()
	defer bp.mu.Unlock()

	if bp.running {
		return fmt.Errorf("batcher already running")
	}

	// Write temporary TOML config for the batcher
	tmpFile, err := os.CreateTemp("", "experiment-batcher-*.toml")
	if err != nil {
		return fmt.Errorf("create temp batcher config: %w", err)
	}
	bp.tmpTOML = tmpFile.Name()

	tomlContent := fmt.Sprintf(`# Auto-generated batcher config for experiment run
[batcher]
max_channel_duration = %d
max_l1_tx_size = %d
max_blocks_per_span_batch = %d
max_pending_transactions = %d
batch_type = %d
compression_algo = "%s"
sub_safety_margin = %d
data_availability_type = "calldata"
compressor = "shadow"
approx_compr_ratio = 0.4
target_num_frames = 1
poll_interval = "2s"

[batcher.metrics]
enabled = true
listen_addr = "0.0.0.0"
listen_port = 7300

[batcher.rpc]
listen_addr = "127.0.0.1"
listen_port = 8548
enable_admin = true

[batcher.throttle]
controller_type = "step"
lower_threshold = 0
upper_threshold = 0
`,
		run.MaxChannelDuration,
		run.MaxL1TxSize,
		run.MaxBlocksPerSpanBatch,
		run.MaxPendingTx,
		run.BatchType,
		run.CompressionAlgo,
		run.SubSafetyMargin,
	)

	if _, err := tmpFile.WriteString(tomlContent); err != nil {
		tmpFile.Close()
		os.Remove(bp.tmpTOML)
		return fmt.Errorf("write batcher config: %w", err)
	}
	tmpFile.Close()

	bp.logger.Info("Batcher config written",
		"path", bp.tmpTOML,
		"max_l1_tx_size", run.MaxL1TxSize,
		"max_channel_duration", run.MaxChannelDuration,
		"max_blocks_per_span_batch", run.MaxBlocksPerSpanBatch,
		"max_pending_tx", run.MaxPendingTx,
	)

	// Resolve private key
	privateKey := target.PrivateKey
	if privateKey != "" && privateKey[0] != '0' {
		privateKey = "0x" + privateKey
	}

	// Build command args
	args := []string{
		"--l1-rpc", target.L1RPC,
		"--l2-rpc", target.L2RPC,
		"--rollup-rpc", target.NodeRPC,
		"--private-key", privateKey,
		"--max-l1-tx-size", fmt.Sprintf("%d", run.MaxL1TxSize),
		"--max-channel-duration", fmt.Sprintf("%d", run.MaxChannelDuration),
		"--sub-safety-margin", fmt.Sprintf("%d", run.SubSafetyMargin),
	}

	ctx, cancel := context.WithCancel(parentCtx)
	bp.cancel = cancel

	bp.cmd = exec.CommandContext(ctx, bp.binPath, args...)
	if bp.logDir != "" {
		f, err := os.Create(filepath.Join(bp.logDir, "batcher.log"))
		if err != nil {
			cancel()
			os.Remove(bp.tmpTOML)
			return fmt.Errorf("create batcher log file: %w", err)
		}
		bp.logFile = f
		bp.cmd.Stdout = f
		bp.cmd.Stderr = f
	} else {
		bp.cmd.Stdout = os.Stdout
		bp.cmd.Stderr = os.Stderr
	}

	if err := bp.cmd.Start(); err != nil {
		cancel()
		os.Remove(bp.tmpTOML)
		return fmt.Errorf("start batcher: %w", err)
	}

	bp.running = true
	bp.logger.Info("Batcher process started", "pid", bp.cmd.Process.Pid)

	// Monitor process in background
	go func() {
		err := bp.cmd.Wait()
		bp.mu.Lock()
		bp.running = false
		bp.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			bp.logger.Error("Batcher process exited unexpectedly", "err", err)
		}
	}()

	return nil
}

// Stop gracefully stops the batcher subprocess.
func (bp *BatcherProcess) Stop() error {
	bp.mu.Lock()
	defer bp.mu.Unlock()

	if !bp.running {
		return nil
	}

	bp.logger.Info("Stopping batcher process...")

	// Signal the context cancellation which sends SIGKILL via exec.CommandContext.
	// First try a graceful SIGINT.
	if bp.cmd != nil && bp.cmd.Process != nil {
		bp.cmd.Process.Signal(os.Interrupt)
	}

	// Give it a moment to shut down gracefully
	done := make(chan struct{})
	go func() {
		for i := 0; i < 50; i++ {
			bp.mu.Lock()
			r := bp.running
			bp.mu.Unlock()
			if !r {
				close(done)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		close(done)
	}()

	select {
	case <-done:
		// Process stopped gracefully
	case <-time.After(6 * time.Second):
		// Force kill via context cancel
		if bp.cancel != nil {
			bp.cancel()
		}
		time.Sleep(500 * time.Millisecond)
	}

	// Clean up temp config and log file
	if bp.tmpTOML != "" {
		os.Remove(bp.tmpTOML)
		bp.tmpTOML = ""
	}
	if bp.logFile != nil {
		bp.logFile.Close()
		bp.logFile = nil
	}

	bp.running = false
	bp.logger.Info("Batcher process stopped")
	return nil
}

// IsRunning returns whether the batcher process is currently running.
func (bp *BatcherProcess) IsRunning() bool {
	bp.mu.Lock()
	defer bp.mu.Unlock()
	return bp.running
}

// ResolveBatcherBinary finds or builds the batcher binary.
// It first checks if the binary exists at the given path, then tries common locations.
func ResolveBatcherBinary(explicitPath string) (string, error) {
	if explicitPath != "" {
		if _, err := os.Stat(explicitPath); err == nil {
			return explicitPath, nil
		}
		return "", fmt.Errorf("batcher binary not found at %s", explicitPath)
	}

	// Try common locations relative to workspace
	candidates := []string{
		"./batcher",
		"./cmd/batcher/batcher",
		filepath.Join(os.Getenv("GOPATH"), "bin", "batcher"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			abs, _ := filepath.Abs(c)
			return abs, nil
		}
	}

	return "", fmt.Errorf("batcher binary not found; build with 'go build -o batcher ./cmd/batcher' or specify --batcher-bin")
}
