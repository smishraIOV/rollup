package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/artifacts"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/bootstrap"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/inspect"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/opcm"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/pipeline"
	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer/state"
	op_service "github.com/ethereum-optimism/optimism/op-service"
	"github.com/ethereum-optimism/optimism/op-service/ioutil"
	"github.com/ethereum-optimism/optimism/op-service/jsonutil"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/params"
)

// DeployerService wraps op-deployer functionality for direct calls
type DeployerService struct {
	cfg    *Config
	logger log.Logger
}

// NewDeployerService creates a new deployer service
func NewDeployerService(cfg *Config, logger log.Logger) *DeployerService {
	return &DeployerService{
		cfg:    cfg,
		logger: logger,
	}
}

// Init initializes the op-deployer workdir with intent and state files
func (d *DeployerService) Init(ctx context.Context) error {
	d.logger.Info("Initializing op-deployer", "workdir", d.cfg.WorkDir)

	// Check if intent already exists (unless --force-redeploy is set)
	intentPath := d.cfg.IntentFilePath()
	if !d.cfg.ForceRedeploy {
		if _, err := os.Stat(intentPath); err == nil {
			d.logger.Info("Intent file already exists, skipping init (use --force-redeploy to override)", "path", intentPath)
			return nil
		}
	}

	// Parse L2 chain ID to common.Hash
	l2ChainID, err := op_service.Parse256BitChainID(fmt.Sprintf("%d", d.cfg.L2ChainID))
	if err != nil {
		return fmt.Errorf("failed to parse L2 chain ID: %w", err)
	}

	initCfg := deployer.InitConfig{
		IntentType: state.IntentTypeCustom,
		L1ChainID:  uint64(d.cfg.L1ChainID),
		Outdir:     d.cfg.WorkDir,
		L2ChainIDs: []common.Hash{l2ChainID},
	}

	if err := deployer.Init(initCfg); err != nil {
		return fmt.Errorf("init failed: %w", err)
	}

	d.logger.Info("Successfully initialized op-deployer intent", "workdir", d.cfg.WorkDir)
	return nil
}

// BootstrapSuperchain deploys the superchain contracts
func (d *DeployerService) BootstrapSuperchain(ctx context.Context) (*opcm.DeploySuperchainOutput, error) {
	d.logger.Info("Bootstrapping superchain")

	// Check if we already have a superchain output file with deployed contracts
	// (unless --force-redeploy is set)
	outfile := d.cfg.SuperchainOutputPath()
	d.logger.Info("Checking for existing superchain deployment", "outfile", outfile)
	if !d.cfg.ForceRedeploy {
		existingOutput, err := d.loadExistingSuperchain(ctx, outfile)
		if err != nil {
			d.logger.Info("Cannot skip superchain bootstrap", "reason", err.Error())
		} else if existingOutput != nil {
			d.logger.Info("Superchain already deployed, skipping bootstrap (use --force-redeploy to override)",
				"superchainConfigProxy", existingOutput.SuperchainConfigProxy.Hex(),
				"protocolVersionsProxy", existingOutput.ProtocolVersionsProxy.Hex(),
				"proxyAdmin", existingOutput.SuperchainProxyAdmin.Hex(),
			)
			// Store extracted addresses in config
			d.cfg.SuperchainConfigProxy = existingOutput.SuperchainConfigProxy.Hex()
			d.cfg.ProtocolVersionsProxy = existingOutput.ProtocolVersionsProxy.Hex()
			d.cfg.SuperchainProxyAdmin = existingOutput.SuperchainProxyAdmin.Hex()
			return existingOutput, nil
		}
	} else {
		d.logger.Info("Force redeploy enabled, will deploy superchain even if it exists")
	}

	// Create artifacts locator from config
	artifactsLocator := new(artifacts.Locator)
	if err := artifactsLocator.UnmarshalText([]byte(d.cfg.ArtifactsLocator)); err != nil {
		return nil, fmt.Errorf("failed to parse artifacts locator '%s': %w", d.cfg.ArtifactsLocator, err)
	}

	// Use a cache directory for artifacts
	cacheDir := d.cfg.CacheDir()

	cfg := bootstrap.SuperchainConfig{
		L1RPCUrl:                   d.cfg.RPCURL,
		PrivateKey:                 d.cfg.PrivateKey,
		L1ChainType:                d.cfg.L1ChainType,
		Logger:                     d.logger,
		ArtifactsLocator:           artifactsLocator,
		CacheDir:                   cacheDir,
		SuperchainProxyAdminOwner:  common.HexToAddress(d.cfg.SuperchainProxyAdminOwner),
		ProtocolVersionsOwner:      common.HexToAddress(d.cfg.ProtocolVersionsOwner),
		Guardian:                   common.HexToAddress(d.cfg.Guardian),
		Paused:                     false,
		RequiredProtocolVersion:    params.OPStackSupport,
		RecommendedProtocolVersion: params.OPStackSupport,
	}

	output, err := bootstrap.Superchain(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("superchain bootstrap failed: %w", err)
	}

	// Write output to file
	if err := jsonutil.WriteJSON(output, ioutil.ToBasicFile(outfile, 0o755)); err != nil {
		return nil, fmt.Errorf("failed to write superchain output: %w", err)
	}

	d.logger.Info("Superchain bootstrap complete",
		"superchainConfigProxy", output.SuperchainConfigProxy.Hex(),
		"protocolVersionsProxy", output.ProtocolVersionsProxy.Hex(),
		"proxyAdmin", output.SuperchainProxyAdmin.Hex(),
	)

	// Store extracted addresses in config
	d.cfg.SuperchainConfigProxy = output.SuperchainConfigProxy.Hex()
	d.cfg.ProtocolVersionsProxy = output.ProtocolVersionsProxy.Hex()
	d.cfg.SuperchainProxyAdmin = output.SuperchainProxyAdmin.Hex()

	return &output, nil
}

// loadExistingSuperchain checks if superchain is already deployed by:
// 1. Loading existing output file
// 2. Verifying contracts have code on-chain
func (d *DeployerService) loadExistingSuperchain(ctx context.Context, outfile string) (*opcm.DeploySuperchainOutput, error) {
	d.logger.Debug("Checking for existing superchain output file", "path", outfile)

	// Check if output file exists
	info, err := os.Stat(outfile)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("output file does not exist: %s", outfile)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to stat output file: %w", err)
	}
	d.logger.Debug("Found superchain output file", "path", outfile, "size", info.Size())

	// Read and parse the output file
	data, err := os.ReadFile(outfile)
	if err != nil {
		return nil, fmt.Errorf("failed to read output file: %w", err)
	}
	d.logger.Debug("Read superchain output file", "bytes", len(data))

	var output opcm.DeploySuperchainOutput
	if err := json.Unmarshal(data, &output); err != nil {
		return nil, fmt.Errorf("failed to parse output file as JSON: %w", err)
	}
	d.logger.Debug("Parsed superchain output",
		"superchainConfigProxy", output.SuperchainConfigProxy.Hex(),
		"protocolVersionsProxy", output.ProtocolVersionsProxy.Hex(),
		"superchainProxyAdmin", output.SuperchainProxyAdmin.Hex())

	// Check if addresses are zero (file exists but empty/invalid data)
	if output.SuperchainConfigProxy == (common.Address{}) {
		return nil, fmt.Errorf("SuperchainConfigProxy address is zero in output file")
	}
	if output.ProtocolVersionsProxy == (common.Address{}) {
		return nil, fmt.Errorf("ProtocolVersionsProxy address is zero in output file")
	}

	// Verify contracts have code on-chain
	d.logger.Debug("Connecting to RPC to verify contracts on-chain", "rpc", d.cfg.RPCURL)
	client, err := ethclient.Dial(d.cfg.RPCURL)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to RPC: %w", err)
	}
	defer client.Close()

	// Check SuperchainConfigProxy has code
	d.logger.Debug("Checking SuperchainConfigProxy code", "address", output.SuperchainConfigProxy.Hex())
	code, err := client.CodeAt(ctx, output.SuperchainConfigProxy, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get code for SuperchainConfigProxy at %s: %w", output.SuperchainConfigProxy.Hex(), err)
	}
	if len(code) == 0 {
		return nil, fmt.Errorf("SuperchainConfigProxy at %s has no code on-chain", output.SuperchainConfigProxy.Hex())
	}
	d.logger.Debug("SuperchainConfigProxy has code", "address", output.SuperchainConfigProxy.Hex(), "codeLen", len(code))

	// Check ProtocolVersionsProxy has code
	d.logger.Debug("Checking ProtocolVersionsProxy code", "address", output.ProtocolVersionsProxy.Hex())
	code, err = client.CodeAt(ctx, output.ProtocolVersionsProxy, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get code for ProtocolVersionsProxy at %s: %w", output.ProtocolVersionsProxy.Hex(), err)
	}
	if len(code) == 0 {
		return nil, fmt.Errorf("ProtocolVersionsProxy at %s has no code on-chain", output.ProtocolVersionsProxy.Hex())
	}
	d.logger.Debug("ProtocolVersionsProxy has code", "address", output.ProtocolVersionsProxy.Hex(), "codeLen", len(code))

	d.logger.Info("Verified existing superchain deployment on-chain",
		"superchainConfigProxy", output.SuperchainConfigProxy.Hex(),
		"protocolVersionsProxy", output.ProtocolVersionsProxy.Hex())

	return &output, nil
}

// Apply runs the deployment pipeline
func (d *DeployerService) Apply(ctx context.Context) error {
	d.logger.Info("Applying deployment", "workdir", d.cfg.WorkDir)

	applyCfg := deployer.ApplyConfig{
		L1RPCUrl:         d.cfg.RPCURL,
		Workdir:          d.cfg.WorkDir,
		PrivateKey:       d.cfg.PrivateKey,
		DeploymentTarget: deployer.DeploymentTargetLive,
		L1ChainType:      d.cfg.L1ChainType,
		Logger:           d.logger,
	}

	if err := deployer.Apply(ctx, applyCfg); err != nil {
		return fmt.Errorf("apply failed: %w", err)
	}

	d.logger.Info("Apply complete")
	return nil
}

// InspectGenesis generates the L2 genesis file
func (d *DeployerService) InspectGenesis(ctx context.Context, outfile string) error {
	d.logger.Info("Inspecting genesis", "outfile", outfile)

	globalState, err := pipeline.ReadState(d.cfg.WorkDir)
	if err != nil {
		return fmt.Errorf("failed to read state: %w", err)
	}

	chainID, err := d.l2ChainIDHash()
	if err != nil {
		return err
	}

	l2Genesis, _, err := pipeline.RenderGenesisAndRollup(globalState, chainID, nil)
	if err != nil {
		return fmt.Errorf("failed to generate genesis: %w", err)
	}

	if err := jsonutil.WriteJSON(l2Genesis, ioutil.ToBasicFile(outfile, 0o666)); err != nil {
		return fmt.Errorf("failed to write genesis: %w", err)
	}

	d.logger.Info("Genesis file written", "outfile", outfile)
	return nil
}

// InspectRollup generates the rollup config file
func (d *DeployerService) InspectRollup(ctx context.Context, outfile string) error {
	d.logger.Info("Inspecting rollup config", "outfile", outfile)

	globalState, err := pipeline.ReadState(d.cfg.WorkDir)
	if err != nil {
		return fmt.Errorf("failed to read state: %w", err)
	}

	chainID, err := d.l2ChainIDHash()
	if err != nil {
		return err
	}

	_, rollupConfig, err := pipeline.RenderGenesisAndRollup(globalState, chainID, nil)
	if err != nil {
		return fmt.Errorf("failed to generate rollup config: %w", err)
	}

	if rollupConfig.HoloceneTime == nil {
		rollupConfig.Genesis.SystemConfig.MarshalPreHolocene = true
	}

	if err := jsonutil.WriteJSON(rollupConfig, ioutil.ToBasicFile(outfile, 0o666)); err != nil {
		return fmt.Errorf("failed to write rollup config: %w", err)
	}

	d.logger.Info("Rollup config written", "outfile", outfile)
	return nil
}

// InspectL1 generates the L1 addresses file
func (d *DeployerService) InspectL1(ctx context.Context, outfile string) error {
	d.logger.Info("Inspecting L1 addresses", "outfile", outfile)

	globalState, err := pipeline.ReadState(d.cfg.WorkDir)
	if err != nil {
		return fmt.Errorf("failed to read state: %w", err)
	}

	chainID, err := d.l2ChainIDHash()
	if err != nil {
		return err
	}

	l1Addrs, err := inspect.L1(globalState, chainID)
	if err != nil {
		return fmt.Errorf("failed to get L1 addresses: %w", err)
	}

	if err := jsonutil.WriteJSON(l1Addrs, ioutil.ToBasicFile(outfile, 0o666)); err != nil {
		return fmt.Errorf("failed to write L1 addresses: %w", err)
	}

	d.logger.Info("L1 addresses written", "outfile", outfile)
	return nil
}

// InspectDeployConfig generates the deploy config file
func (d *DeployerService) InspectDeployConfig(ctx context.Context, outfile string) error {
	d.logger.Info("Inspecting deploy config", "outfile", outfile)

	globalState, err := pipeline.ReadState(d.cfg.WorkDir)
	if err != nil {
		return fmt.Errorf("failed to read state: %w", err)
	}

	if globalState.AppliedIntent == nil {
		return fmt.Errorf("chain state is not applied - run apply first")
	}

	chainID, err := d.l2ChainIDHash()
	if err != nil {
		return err
	}

	chainIntent, err := globalState.AppliedIntent.Chain(chainID)
	if err != nil {
		return fmt.Errorf("failed to get chain intent: %w", err)
	}

	chainState, err := globalState.Chain(chainID)
	if err != nil {
		return fmt.Errorf("failed to get chain state: %w", err)
	}

	deployConfig, err := state.CombineDeployConfig(
		globalState.AppliedIntent,
		chainIntent,
		globalState,
		chainState,
	)
	if err != nil {
		return fmt.Errorf("failed to combine deploy config: %w", err)
	}

	if err := jsonutil.WriteJSON(deployConfig, ioutil.ToBasicFile(outfile, 0o666)); err != nil {
		return fmt.Errorf("failed to write deploy config: %w", err)
	}

	d.logger.Info("Deploy config written", "outfile", outfile)
	return nil
}

// InspectL2Semvers generates the L2 semvers file
func (d *DeployerService) InspectL2Semvers(ctx context.Context, outfile string) error {
	d.logger.Info("Inspecting L2 semvers", "outfile", outfile)

	globalState, err := pipeline.ReadState(d.cfg.WorkDir)
	if err != nil {
		return fmt.Errorf("failed to read state: %w", err)
	}

	chainID, err := d.l2ChainIDHash()
	if err != nil {
		return err
	}

	chainState, err := globalState.Chain(chainID)
	if err != nil {
		return fmt.Errorf("failed to get chain state: %w", err)
	}

	intent := globalState.AppliedIntent
	if intent == nil {
		return fmt.Errorf("can only run this command following a full apply")
	}
	if chainState.Allocs == nil {
		return fmt.Errorf("chain state does not have allocs")
	}

	artifactsFS, err := artifacts.Download(ctx, intent.L2ContractsLocator, ioutil.BarProgressor(), "")
	if err != nil {
		return fmt.Errorf("failed to download L2 artifacts: %w", err)
	}

	semvers, err := inspect.L2Semvers(inspect.L2SemversConfig{
		Lgr:        d.logger,
		Artifacts:  artifactsFS,
		ChainState: chainState,
	})
	if err != nil {
		return fmt.Errorf("failed to get L2 semvers: %w", err)
	}

	if err := jsonutil.WriteJSON(semvers, ioutil.ToBasicFile(outfile, 0o666)); err != nil {
		return fmt.Errorf("failed to write L2 semvers: %w", err)
	}

	d.logger.Info("L2 semvers written", "outfile", outfile)
	return nil
}

// l2ChainIDHash converts L2 chain ID to common.Hash
func (d *DeployerService) l2ChainIDHash() (common.Hash, error) {
	return op_service.Parse256BitChainID(fmt.Sprintf("%d", d.cfg.L2ChainID))
}

// createLogger creates a logger for the deployer service
func createLogger() log.Logger {
	logLevel := log.LevelInfo
	if lvl := os.Getenv("DEPLOYER_LOG_LEVEL"); lvl != "" {
		switch strings.ToLower(lvl) {
		case "trace":
			logLevel = log.LevelTrace
		case "debug":
			logLevel = log.LevelDebug
		case "info":
			logLevel = log.LevelInfo
		case "warn":
			logLevel = log.LevelWarn
		case "error":
			logLevel = log.LevelError
		}
	}

	handler := log.NewTerminalHandlerWithLevel(os.Stdout, logLevel, true)
	return log.NewLogger(handler).With("module", "run-setup")
}
