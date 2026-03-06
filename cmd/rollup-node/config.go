package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-batcher/batcher"
	batcherconfig "github.com/ethereum-optimism/optimism/op-batcher/config"
	batcherflags "github.com/ethereum-optimism/optimism/op-batcher/flags"
	"github.com/ethereum-optimism/optimism/op-node/config"
	"github.com/ethereum-optimism/optimism/op-node/rollup/derive"
	"github.com/ethereum-optimism/optimism/op-node/rollup/finality"
	opsync "github.com/ethereum-optimism/optimism/op-node/rollup/sync"
	ps "github.com/ethereum-optimism/optimism/op-proposer/proposer"
	oplog "github.com/ethereum-optimism/optimism/op-service/log"
	opmetrics "github.com/ethereum-optimism/optimism/op-service/metrics"
	"github.com/ethereum-optimism/optimism/op-service/oppprof"
	oprpc "github.com/ethereum-optimism/optimism/op-service/rpc"
	"github.com/ethereum-optimism/optimism/op-service/sources"
	"github.com/ethereum-optimism/optimism/op-service/txmgr"
)

// Duration wraps time.Duration for TOML string parsing (e.g. "2s", "100ms", "5m").
type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalText(text []byte) error {
	var err error
	d.Duration, err = time.ParseDuration(string(text))
	return err
}

// RollupNodeConfig is the top-level TOML configuration for rollup-node.
// All fields use pointer types so that "not set" (nil) is distinguishable from zero values.
type RollupNodeConfig struct {
	// Core settings (replace CLI flags when set)
	L1RPC         *string `toml:"l1_rpc"`
	L1Beacon      *string `toml:"l1_beacon"`
	L1ChainConfig *string `toml:"l1_chain_config"`
	RollupConfig  *string `toml:"rollup_config"`
	Genesis       *string `toml:"genesis"`
	Datadir       *string `toml:"datadir"`
	JWTSecret     *string `toml:"jwt_secret"`
	Sequencer     *bool   `toml:"sequencer"`

	// When true, write logs to <workdir>/logs/node.log in addition to stdout.
	LogToFile *bool `toml:"log_to_file"`

	// Global log level applied to all components unless overridden per-component.
	// Valid values: trace, debug, info, warn, error, crit. Defaults to "info".
	LogLevel *string `toml:"log_level"`

	// Workdir enables auto-discovery of deployment artifacts.
	// When set, rollup_config, genesis, l1_chain_config, and datadir default to
	// paths inside this directory, and the proposer's dgf_address is read from
	// deployment_state.json if not explicitly configured.
	// Relative paths are resolved from the config file's directory.
	Workdir *string `toml:"workdir"`

	// Master private key used to derive batcher/proposer keys when they are
	// not explicitly set. Uses the same keccak256-based derivation as
	// deploy-rollup so operators only need to manage a single secret.
	MasterPrivateKey *string `toml:"master_private_key"`

	Batcher   *BatcherTOML   `toml:"batcher"`
	Proposer  *ProposerTOML  `toml:"proposer"`
	Node      *NodeTOML      `toml:"node"`
	Execution *ExecutionTOML `toml:"execution"`

	// configDir is the directory containing the TOML config file,
	// used for resolving relative paths. Set by loadConfig.
	configDir string
}

// --- Batcher TOML ---

type BatcherTOML struct {
	Enabled    *bool   `toml:"enabled"`
	PrivateKey *string `toml:"private_key"`

	PollInterval           *Duration `toml:"poll_interval"`
	MaxChannelDuration     *uint64   `toml:"max_channel_duration"`
	MaxL1TxSize            *uint64   `toml:"max_l1_tx_size"`
	SubSafetyMargin        *uint64   `toml:"sub_safety_margin"`
	MaxPendingTransactions *uint64   `toml:"max_pending_transactions"`
	MaxBlocksPerSpanBatch  *int      `toml:"max_blocks_per_span_batch"`
	TargetNumFrames        *int      `toml:"target_num_frames"`
	ApproxComprRatio       *float64  `toml:"approx_compr_ratio"`
	Compressor             *string   `toml:"compressor"`
	CompressionAlgo        *string   `toml:"compression_algo"`
	Stopped                *bool     `toml:"stopped"`
	WaitNodeSync           *bool     `toml:"wait_node_sync"`
	CheckRecentTxsDepth    *int      `toml:"check_recent_txs_depth"`
	BatchType              *uint     `toml:"batch_type"`
	DataAvailabilityType   *string   `toml:"data_availability_type"`

	TxMgr    *TxMgrTOML    `toml:"txmgr"`
	Log      *LogTOML      `toml:"log"`
	Metrics  *MetricsTOML  `toml:"metrics"`
	Pprof    *PprofTOML    `toml:"pprof"`
	RPC      *RPCTOML      `toml:"rpc"`
	Throttle *ThrottleTOML `toml:"throttle"`
}

type ThrottleTOML struct {
	ControllerType      *string `toml:"controller_type"`
	LowerThreshold      *uint64 `toml:"lower_threshold"`
	UpperThreshold      *uint64 `toml:"upper_threshold"`
	TxSizeLowerLimit    *uint64 `toml:"tx_size_lower_limit"`
	TxSizeUpperLimit    *uint64 `toml:"tx_size_upper_limit"`
	BlockSizeLowerLimit *uint64 `toml:"block_size_lower_limit"`
	BlockSizeUpperLimit *uint64 `toml:"block_size_upper_limit"`
}

// --- Proposer TOML ---

type ProposerTOML struct {
	Enabled    *bool   `toml:"enabled"`
	PrivateKey *string `toml:"private_key"`

	PollInterval                 *Duration `toml:"poll_interval"`
	AllowNonFinalized            *bool     `toml:"allow_non_finalized"`
	ActiveSequencerCheckDuration *Duration `toml:"active_sequencer_check_duration"`
	WaitNodeSync                 *bool     `toml:"wait_node_sync"`
	DGFAddress                   *string   `toml:"dgf_address"`
	ProposalInterval             *Duration `toml:"proposal_interval"`
	DisputeGameType              *uint32   `toml:"dispute_game_type"`

	TxMgr   *TxMgrTOML   `toml:"txmgr"`
	Log     *LogTOML     `toml:"log"`
	Metrics *MetricsTOML `toml:"metrics"`
	Pprof   *PprofTOML   `toml:"pprof"`
	RPC     *RPCTOML     `toml:"rpc"`
}

// --- Node (op-node) TOML ---

type NodeTOML struct {
	L1EpochPollInterval *Duration `toml:"l1_epoch_poll_interval"`
	SafeDBPath          *string   `toml:"safe_db_path"`
	RollupHalt          *string   `toml:"rollup_halt"`

	L1      *NodeL1TOML     `toml:"l1"`
	Beacon  *NodeBeaconTOML `toml:"beacon"`
	Driver  *NodeDriverTOML `toml:"driver"`
	Sync    *NodeSyncTOML   `toml:"sync"`
	Log     *LogTOML        `toml:"log"`
	RPC     *RPCTOML        `toml:"rpc"`
	Metrics *MetricsTOML    `toml:"metrics"`
	Pprof   *PprofTOML      `toml:"pprof"`
}

type NodeL1TOML struct {
	TrustRPC         *bool     `toml:"trust_rpc"`
	RPCKind          *string   `toml:"rpc_kind"`
	RateLimit        *float64  `toml:"rate_limit"`
	BatchSize        *int      `toml:"batch_size"`
	HttpPollInterval *Duration `toml:"http_poll_interval"`
	MaxConcurrency   *int      `toml:"max_concurrency"`
	CacheSize        *uint     `toml:"cache_size"`
}

type NodeBeaconTOML struct {
	CheckIgnore      *bool `toml:"check_ignore"`
	FetchAllSidecars *bool `toml:"fetch_all_sidecars"`
}

type NodeDriverTOML struct {
	VerifierConfDepth        *uint64   `toml:"verifier_conf_depth"`
	SequencerConfDepth       *uint64   `toml:"sequencer_conf_depth"`
	SequencerStopped         *bool     `toml:"sequencer_stopped"`
	SequencerMaxSafeLag      *uint64   `toml:"sequencer_max_safe_lag"`
	SequencerSealingDuration *Duration `toml:"sequencer_sealing_duration"`
	FinalityLookback         *uint64   `toml:"finality_lookback"`
	FinalityDelay            *uint64   `toml:"finality_delay"`
}

type NodeSyncTOML struct {
	SyncMode           *string `toml:"sync_mode"`
	SkipSyncStartCheck *bool   `toml:"skip_sync_start_check"`
}

// --- Execution (op-geth) TOML ---

type ExecutionTOML struct {
	Log *LogTOML `toml:"log"`
}

// --- Shared sub-configs ---

type TxMgrTOML struct {
	NumConfirmations          *uint64   `toml:"num_confirmations"`
	SafeAbortNonceTooLowCount *uint64   `toml:"safe_abort_nonce_too_low_count"`
	FeeLimitMultiplier        *uint64   `toml:"fee_limit_multiplier"`
	FeeLimitThresholdGwei     *float64  `toml:"fee_limit_threshold_gwei"`
	MinBaseFeeGwei            *float64  `toml:"min_base_fee_gwei"`
	MinTipCapGwei             *float64  `toml:"min_tip_cap_gwei"`
	MaxBaseFeeGwei            *float64  `toml:"max_base_fee_gwei"`
	MaxTipCapGwei             *float64  `toml:"max_tip_cap_gwei"`
	RebroadcastInterval       *Duration `toml:"rebroadcast_interval"`
	ResubmissionTimeout       *Duration `toml:"resubmission_timeout"`
	NetworkTimeout            *Duration `toml:"network_timeout"`
	RetryInterval             *Duration `toml:"retry_interval"`
	MaxRetries                *uint64   `toml:"max_retries"`
	TxSendTimeout             *Duration `toml:"tx_send_timeout"`
	TxNotInMempoolTimeout     *Duration `toml:"tx_not_in_mempool_timeout"`
	ReceiptQueryInterval      *Duration `toml:"receipt_query_interval"`
}

type LogTOML struct {
	Level  *string `toml:"level"`
	Color  *bool   `toml:"color"`
	Format *string `toml:"format"`
}

type MetricsTOML struct {
	Enabled    *bool   `toml:"enabled"`
	ListenAddr *string `toml:"listen_addr"`
	ListenPort *int    `toml:"listen_port"`
}

type PprofTOML struct {
	Enabled    *bool   `toml:"enabled"`
	ListenAddr *string `toml:"listen_addr"`
	ListenPort *int    `toml:"listen_port"`
}

type RPCTOML struct {
	ListenAddr  *string `toml:"listen_addr"`
	ListenPort  *int    `toml:"listen_port"`
	EnableAdmin *bool   `toml:"enable_admin"`
}

// loadConfig parses a TOML configuration file and returns the parsed config.
// Relative paths in the config are resolved from the config file's directory.
func loadConfig(path string) (*RollupNodeConfig, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve config path: %w", err)
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var cfg RollupNodeConfig
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	cfg.configDir = filepath.Dir(absPath)

	// Resolve workdir-based defaults
	if err := cfg.resolveWorkdir(); err != nil {
		return nil, fmt.Errorf("failed to resolve workdir: %w", err)
	}

	// Log warnings for private keys in config
	if cfg.MasterPrivateKey != nil {
		log.Warn("Master private key loaded from config file -- ensure this file is not committed to version control")
	}
	if cfg.Batcher != nil && cfg.Batcher.PrivateKey != nil {
		log.Warn("Batcher private key loaded from config file -- ensure this file is not committed to version control")
	}
	if cfg.Proposer != nil && cfg.Proposer.PrivateKey != nil {
		log.Warn("Proposer private key loaded from config file -- ensure this file is not committed to version control")
	}

	return &cfg, nil
}

// resolvePath resolves a path relative to the config file's directory.
// Absolute paths are returned as-is.
func (c *RollupNodeConfig) resolvePath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.configDir, p)
}

// resolveWorkdir fills in default paths from the workdir when they are not
// explicitly set in the TOML. It also reads deployment_state.json for the
// proposer's DGF address if not explicitly configured.
func (c *RollupNodeConfig) resolveWorkdir() error {
	if c.Workdir == nil {
		return nil
	}

	workdir := c.resolvePath(*c.Workdir)

	// Auto-discover standard deployment artifacts
	setIfNil := func(field **string, path string) {
		if *field == nil {
			if _, err := os.Stat(path); err == nil {
				*field = &path
			}
		} else {
			// Resolve the explicit value relative to configDir
			resolved := c.resolvePath(**field)
			*field = &resolved
		}
	}

	setIfNil(&c.RollupConfig, filepath.Join(workdir, "rollup.json"))
	setIfNil(&c.Genesis, filepath.Join(workdir, "genesis.json"))
	setIfNil(&c.L1ChainConfig, filepath.Join(workdir, "l1-chainconfig.json"))

	if c.Datadir == nil {
		defaultDatadir := filepath.Join(workdir, "op-geth-data")
		c.Datadir = &defaultDatadir
	} else {
		resolved := c.resolvePath(*c.Datadir)
		c.Datadir = &resolved
	}

	// Resolve other path fields relative to configDir
	if c.JWTSecret != nil {
		resolved := c.resolvePath(*c.JWTSecret)
		c.JWTSecret = &resolved
	}

	// Auto-discover DGF address from deployment_state.json
	if c.Proposer != nil && (c.Proposer.DGFAddress == nil || *c.Proposer.DGFAddress == "") {
		dgfAddr := readDGFFromDeploymentState(filepath.Join(workdir, "deployment_state.json"))
		if dgfAddr != "" {
			c.Proposer.DGFAddress = &dgfAddr
			log.Info("Auto-discovered DisputeGameFactory address from deployment_state.json", "address", dgfAddr)
		}
	}

	return nil
}

// deploymentStateJSON is a minimal struct for extracting addresses from deployment_state.json.
type deploymentStateJSON struct {
	OpChain *struct {
		DisputeGameFactoryProxy string `json:"disputeGameFactoryProxy"`
	} `json:"opChain"`
}

// readDGFFromDeploymentState reads the DisputeGameFactoryProxy address from a deployment_state.json file.
func readDGFFromDeploymentState(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var state deploymentStateJSON
	if err := json.Unmarshal(data, &state); err != nil {
		return ""
	}
	if state.OpChain == nil {
		return ""
	}
	return state.OpChain.DisputeGameFactoryProxy
}

// CoreSetting resolves a string setting with precedence: CLI (if set) > TOML > fallback.
func CoreSetting(cliIsSet bool, cliValue string, tomlValue *string, fallback string) string {
	if cliIsSet {
		return cliValue
	}
	if tomlValue != nil && *tomlValue != "" {
		return *tomlValue
	}
	return fallback
}

// CoreBool resolves a bool setting with precedence: CLI (if set) > TOML > fallback.
func CoreBool(cliIsSet bool, cliValue bool, tomlValue *bool, fallback bool) bool {
	if cliIsSet {
		return cliValue
	}
	if tomlValue != nil {
		return *tomlValue
	}
	return fallback
}

// --- Apply methods ---
// These overlay non-nil TOML values onto the hardcoded config structs.

func (t *BatcherTOML) applyTo(cfg *batcher.CLIConfig) {
	if t == nil {
		return
	}

	if t.PollInterval != nil {
		cfg.PollInterval = t.PollInterval.Duration
	}
	if t.MaxChannelDuration != nil {
		cfg.MaxChannelDuration = *t.MaxChannelDuration
	}
	if t.MaxL1TxSize != nil {
		cfg.MaxL1TxSize = *t.MaxL1TxSize
	}
	if t.SubSafetyMargin != nil {
		cfg.SubSafetyMargin = *t.SubSafetyMargin
	}
	if t.MaxPendingTransactions != nil {
		cfg.MaxPendingTransactions = *t.MaxPendingTransactions
	}
	if t.MaxBlocksPerSpanBatch != nil {
		cfg.MaxBlocksPerSpanBatch = *t.MaxBlocksPerSpanBatch
	}
	if t.TargetNumFrames != nil {
		cfg.TargetNumFrames = *t.TargetNumFrames
	}
	if t.ApproxComprRatio != nil {
		cfg.ApproxComprRatio = *t.ApproxComprRatio
	}
	if t.Compressor != nil {
		cfg.Compressor = *t.Compressor
	}
	if t.CompressionAlgo != nil {
		cfg.CompressionAlgo = derive.CompressionAlgo(*t.CompressionAlgo)
	}
	if t.Stopped != nil {
		cfg.Stopped = *t.Stopped
	}
	if t.WaitNodeSync != nil {
		cfg.WaitNodeSync = *t.WaitNodeSync
	}
	if t.CheckRecentTxsDepth != nil {
		cfg.CheckRecentTxsDepth = *t.CheckRecentTxsDepth
	}
	if t.BatchType != nil {
		cfg.BatchType = *t.BatchType
	}
	if t.DataAvailabilityType != nil {
		cfg.DataAvailabilityType = batcherflags.DataAvailabilityType(*t.DataAvailabilityType)
	}

	t.TxMgr.applyTo(&cfg.TxMgrConfig)
	t.Log.applyToLog(&cfg.LogConfig)
	t.Metrics.applyToMetrics(&cfg.MetricsConfig)
	t.Pprof.applyToPprof(&cfg.PprofConfig)
	t.RPC.applyToRPC(&cfg.RPC)
	t.Throttle.applyTo(&cfg.ThrottleConfig)
}

func (t *ThrottleTOML) applyTo(cfg *batcher.ThrottleConfig) {
	if t == nil {
		return
	}
	if t.ControllerType != nil {
		cfg.ControllerType = batcherconfig.ThrottleControllerType(*t.ControllerType)
	}
	if t.LowerThreshold != nil {
		cfg.LowerThreshold = *t.LowerThreshold
	}
	if t.UpperThreshold != nil {
		cfg.UpperThreshold = *t.UpperThreshold
	}
	if t.TxSizeLowerLimit != nil {
		cfg.TxSizeLowerLimit = *t.TxSizeLowerLimit
	}
	if t.TxSizeUpperLimit != nil {
		cfg.TxSizeUpperLimit = *t.TxSizeUpperLimit
	}
	if t.BlockSizeLowerLimit != nil {
		cfg.BlockSizeLowerLimit = *t.BlockSizeLowerLimit
	}
	if t.BlockSizeUpperLimit != nil {
		cfg.BlockSizeUpperLimit = *t.BlockSizeUpperLimit
	}
}

func (t *ProposerTOML) applyTo(cfg *ps.CLIConfig) {
	if t == nil {
		return
	}

	if t.PollInterval != nil {
		cfg.PollInterval = t.PollInterval.Duration
	}
	if t.AllowNonFinalized != nil {
		cfg.AllowNonFinalized = *t.AllowNonFinalized
	}
	if t.ActiveSequencerCheckDuration != nil {
		cfg.ActiveSequencerCheckDuration = t.ActiveSequencerCheckDuration.Duration
	}
	if t.WaitNodeSync != nil {
		cfg.WaitNodeSync = *t.WaitNodeSync
	}
	if t.DGFAddress != nil {
		cfg.DGFAddress = *t.DGFAddress
	}
	if t.ProposalInterval != nil {
		cfg.ProposalInterval = t.ProposalInterval.Duration
	}
	if t.DisputeGameType != nil {
		cfg.DisputeGameType = *t.DisputeGameType
	}

	t.TxMgr.applyTo(&cfg.TxMgrConfig)
	t.Log.applyToLog(&cfg.LogConfig)
	t.Metrics.applyToMetrics(&cfg.MetricsConfig)
	t.Pprof.applyToPprof(&cfg.PprofConfig)
	t.RPC.applyToRPC(&cfg.RPCConfig)
}

// applyToNodeConfig applies TOML overrides to the op-node config.
// It only touches fields that can be serialized; function fields like Cancel are left untouched.
func (t *NodeTOML) applyToNodeConfig(nodeCfg *config.Config) {
	if t == nil {
		return
	}

	if t.L1EpochPollInterval != nil {
		nodeCfg.L1EpochPollInterval = t.L1EpochPollInterval.Duration
	}
	if t.SafeDBPath != nil {
		nodeCfg.SafeDBPath = *t.SafeDBPath
	}
	if t.RollupHalt != nil {
		nodeCfg.RollupHalt = *t.RollupHalt
	}

	t.L1.applyTo(nodeCfg)
	t.Beacon.applyTo(nodeCfg)
	t.Driver.applyTo(nodeCfg)
	t.Sync.applyTo(nodeCfg)
	t.RPC.applyToRPC(&nodeCfg.RPC)
	t.Metrics.applyToMetrics(&nodeCfg.Metrics)
	t.Pprof.applyToPprof(&nodeCfg.Pprof)
}

func (t *NodeL1TOML) applyTo(nodeCfg *config.Config) {
	if t == nil {
		return
	}
	l1, ok := nodeCfg.L1.(*config.L1EndpointConfig)
	if !ok || l1 == nil {
		return
	}
	if t.TrustRPC != nil {
		l1.L1TrustRPC = *t.TrustRPC
	}
	if t.RPCKind != nil {
		l1.L1RPCKind = sources.RPCProviderKind(*t.RPCKind)
	}
	if t.RateLimit != nil {
		l1.RateLimit = *t.RateLimit
	}
	if t.BatchSize != nil {
		l1.BatchSize = *t.BatchSize
	}
	if t.HttpPollInterval != nil {
		l1.HttpPollInterval = t.HttpPollInterval.Duration
	}
	if t.MaxConcurrency != nil {
		l1.MaxConcurrency = *t.MaxConcurrency
	}
	if t.CacheSize != nil {
		l1.CacheSize = *t.CacheSize
	}
}

func (t *NodeBeaconTOML) applyTo(nodeCfg *config.Config) {
	if t == nil {
		return
	}
	beacon, ok := nodeCfg.Beacon.(*config.L1BeaconEndpointConfig)
	if !ok || beacon == nil {
		return
	}
	if t.CheckIgnore != nil {
		beacon.BeaconCheckIgnore = *t.CheckIgnore
	}
	if t.FetchAllSidecars != nil {
		beacon.BeaconFetchAllSidecars = *t.FetchAllSidecars
	}
}

func (t *NodeDriverTOML) applyTo(nodeCfg *config.Config) {
	if t == nil {
		return
	}
	if t.VerifierConfDepth != nil {
		nodeCfg.Driver.VerifierConfDepth = *t.VerifierConfDepth
	}
	if t.SequencerConfDepth != nil {
		nodeCfg.Driver.SequencerConfDepth = *t.SequencerConfDepth
	}
	if t.SequencerStopped != nil {
		nodeCfg.Driver.SequencerStopped = *t.SequencerStopped
	}
	if t.SequencerMaxSafeLag != nil {
		nodeCfg.Driver.SequencerMaxSafeLag = *t.SequencerMaxSafeLag
	}
	if t.SequencerSealingDuration != nil {
		nodeCfg.Driver.SequencerSealingDuration = t.SequencerSealingDuration.Duration
	}
	if t.FinalityLookback != nil || t.FinalityDelay != nil {
		if nodeCfg.Driver.Finalizer == nil {
			nodeCfg.Driver.Finalizer = &finality.Config{}
		}
		if t.FinalityLookback != nil {
			nodeCfg.Driver.Finalizer.FinalityLookback = t.FinalityLookback
		}
		if t.FinalityDelay != nil {
			nodeCfg.Driver.Finalizer.FinalityDelay = t.FinalityDelay
		}
	}
}

func (t *NodeSyncTOML) applyTo(nodeCfg *config.Config) {
	if t == nil {
		return
	}
	if t.SyncMode != nil {
		mode, err := opsync.StringToMode(*t.SyncMode)
		if err == nil {
			nodeCfg.Sync.SyncMode = mode
		}
	}
	if t.SkipSyncStartCheck != nil {
		nodeCfg.Sync.SkipSyncStartCheck = *t.SkipSyncStartCheck
	}
}

// --- Shared apply helpers ---

func (t *TxMgrTOML) applyTo(cfg *txmgr.CLIConfig) {
	if t == nil {
		return
	}
	if t.NumConfirmations != nil {
		cfg.NumConfirmations = *t.NumConfirmations
	}
	if t.SafeAbortNonceTooLowCount != nil {
		cfg.SafeAbortNonceTooLowCount = *t.SafeAbortNonceTooLowCount
	}
	if t.FeeLimitMultiplier != nil {
		cfg.FeeLimitMultiplier = *t.FeeLimitMultiplier
	}
	if t.FeeLimitThresholdGwei != nil {
		cfg.FeeLimitThresholdGwei = *t.FeeLimitThresholdGwei
	}
	if t.MinBaseFeeGwei != nil {
		cfg.MinBaseFeeGwei = *t.MinBaseFeeGwei
	}
	if t.MinTipCapGwei != nil {
		cfg.MinTipCapGwei = *t.MinTipCapGwei
	}
	if t.MaxBaseFeeGwei != nil {
		cfg.MaxBaseFeeGwei = *t.MaxBaseFeeGwei
	}
	if t.MaxTipCapGwei != nil {
		cfg.MaxTipCapGwei = *t.MaxTipCapGwei
	}
	if t.RebroadcastInterval != nil {
		cfg.RebroadcastInterval = t.RebroadcastInterval.Duration
	}
	if t.ResubmissionTimeout != nil {
		cfg.ResubmissionTimeout = t.ResubmissionTimeout.Duration
	}
	if t.NetworkTimeout != nil {
		cfg.NetworkTimeout = t.NetworkTimeout.Duration
	}
	if t.RetryInterval != nil {
		cfg.RetryInterval = t.RetryInterval.Duration
	}
	if t.MaxRetries != nil {
		cfg.MaxRetries = *t.MaxRetries
	}
	if t.TxSendTimeout != nil {
		cfg.TxSendTimeout = t.TxSendTimeout.Duration
	}
	if t.TxNotInMempoolTimeout != nil {
		cfg.TxNotInMempoolTimeout = t.TxNotInMempoolTimeout.Duration
	}
	if t.ReceiptQueryInterval != nil {
		cfg.ReceiptQueryInterval = t.ReceiptQueryInterval.Duration
	}
}

func (t *LogTOML) applyToLog(cfg *oplog.CLIConfig) {
	if t == nil {
		return
	}
	if t.Level != nil {
		cfg.Level = parseLogLevel(*t.Level)
	}
	if t.Color != nil {
		cfg.Color = *t.Color
	}
	if t.Format != nil {
		cfg.Format = oplog.FormatType(*t.Format)
	}
}

func (t *MetricsTOML) applyToMetrics(cfg *opmetrics.CLIConfig) {
	if t == nil {
		return
	}
	if t.Enabled != nil {
		cfg.Enabled = *t.Enabled
	}
	if t.ListenAddr != nil {
		cfg.ListenAddr = *t.ListenAddr
	}
	if t.ListenPort != nil {
		cfg.ListenPort = *t.ListenPort
	}
}

func (t *PprofTOML) applyToPprof(cfg *oppprof.CLIConfig) {
	if t == nil {
		return
	}
	if t.Enabled != nil {
		cfg.ListenEnabled = *t.Enabled
	}
	if t.ListenAddr != nil {
		cfg.ListenAddr = *t.ListenAddr
	}
	if t.ListenPort != nil {
		cfg.ListenPort = *t.ListenPort
	}
}

func (t *RPCTOML) applyToRPC(cfg *oprpc.CLIConfig) {
	if t == nil {
		return
	}
	if t.ListenAddr != nil {
		cfg.ListenAddr = *t.ListenAddr
	}
	if t.ListenPort != nil {
		cfg.ListenPort = *t.ListenPort
	}
	if t.EnableAdmin != nil {
		cfg.EnableAdmin = *t.EnableAdmin
	}
}

func parseLogLevel(s string) slog.Level {
	switch s {
	case "trace":
		return slog.LevelDebug - 4
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	case "crit":
		return slog.LevelError + 4
	default:
		return slog.LevelInfo
	}
}
