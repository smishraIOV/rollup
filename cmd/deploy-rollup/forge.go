package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ForgeExecutor handles execution of forge scripts
type ForgeExecutor struct {
	cfg          *Config
	contractsDir string
}

// NewForgeExecutor creates a new forge executor
func NewForgeExecutor(cfg *Config) *ForgeExecutor {
	return &ForgeExecutor{
		cfg:          cfg,
		contractsDir: cfg.ContractsDir(),
	}
}

// ForgeScriptInput holds input configuration for a forge script
type ForgeScriptInput struct {
	// Script path relative to contracts-bedrock/scripts/deploy/
	Script string
	// Signature to call (e.g., "run(string)")
	Sig string
	// Arguments to pass to the signature
	SigArgs []string
	// Environment variables to set
	Env map[string]string
}

// ForgeScriptResult holds the result of running a forge script
type ForgeScriptResult struct {
	Success      bool
	Output       string
	BroadcastDir string
	Duration     time.Duration
}

// RunScript executes a forge script with RSK-compatible flags
func (f *ForgeExecutor) RunScript(ctx context.Context, input ForgeScriptInput, logger *StepLogger) (*ForgeScriptResult, error) {
	startTime := time.Now()

	// Build forge command with RSK-specific flags
	args := []string{
		"script",
		input.Script,
		"--rpc-url", f.cfg.RPCURL,
		"--private-key", f.cfg.PrivateKeyWith0x(),
		"--broadcast",
		"--legacy", // RSK: Use legacy transaction format (no EIP-1559)
		"--slow",   // RSK: Synchronous mode - wait for each tx to be mined
		"-vvvv",    // Verbose output for debugging
	}

	// Add signature and arguments if provided
	if input.Sig != "" {
		args = append(args, "--sig", input.Sig)
		args = append(args, input.SigArgs...)
	}

	cmd := exec.CommandContext(ctx, "forge", args...)
	cmd.Dir = f.contractsDir

	// Set up environment
	cmd.Env = os.Environ()
	for k, v := range input.Env {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, v))
	}

	// Log command being executed
	cmdStr := fmt.Sprintf("forge %s", strings.Join(args, " "))
	logger.Printf("=== Executing: %s ===\n", cmdStr)
	logger.Printf("=== Working directory: %s ===\n", f.contractsDir)
	logger.Printf("=== Started at: %s ===\n\n", time.Now().Format(time.RFC3339))

	// Capture both stdout and stderr
	var outputBuffer bytes.Buffer
	multiWriter := io.MultiWriter(&outputBuffer, logger)
	cmd.Stdout = multiWriter
	cmd.Stderr = multiWriter

	// Run the command
	err := cmd.Run()
	duration := time.Since(startTime)

	result := &ForgeScriptResult{
		Success:  err == nil,
		Output:   outputBuffer.String(),
		Duration: duration,
	}

	// Find broadcast directory
	result.BroadcastDir = f.findBroadcastDir(input.Script)

	logger.Printf("\n=== Completed in %.1fs (success=%v) ===\n", duration.Seconds(), result.Success)

	if err != nil {
		return result, fmt.Errorf("forge script failed: %w", err)
	}

	return result, nil
}

// L2GenesisInput matches the Input struct in L2Genesis.s.sol
type L2GenesisInput struct {
	L1ChainID                                uint64 `json:"l1ChainID"`
	L2ChainID                                uint64 `json:"l2ChainID"`
	L1CrossDomainMessengerProxy              string `json:"l1CrossDomainMessengerProxy"`
	L1StandardBridgeProxy                    string `json:"l1StandardBridgeProxy"`
	L1ERC721BridgeProxy                      string `json:"l1ERC721BridgeProxy"`
	OpChainProxyAdminOwner                   string `json:"opChainProxyAdminOwner"`
	SequencerFeeVaultRecipient               string `json:"sequencerFeeVaultRecipient"`
	SequencerFeeVaultMinimumWithdrawalAmount uint64 `json:"sequencerFeeVaultMinimumWithdrawalAmount"`
	SequencerFeeVaultWithdrawalNetwork       uint64 `json:"sequencerFeeVaultWithdrawalNetwork"`
	BaseFeeVaultRecipient                    string `json:"baseFeeVaultRecipient"`
	BaseFeeVaultMinimumWithdrawalAmount      uint64 `json:"baseFeeVaultMinimumWithdrawalAmount"`
	BaseFeeVaultWithdrawalNetwork            uint64 `json:"baseFeeVaultWithdrawalNetwork"`
	L1FeeVaultRecipient                      string `json:"l1FeeVaultRecipient"`
	L1FeeVaultMinimumWithdrawalAmount        uint64 `json:"l1FeeVaultMinimumWithdrawalAmount"`
	L1FeeVaultWithdrawalNetwork              uint64 `json:"l1FeeVaultWithdrawalNetwork"`
	OperatorFeeVaultRecipient                string `json:"operatorFeeVaultRecipient"`
	OperatorFeeVaultMinimumWithdrawalAmount  uint64 `json:"operatorFeeVaultMinimumWithdrawalAmount"`
	OperatorFeeVaultWithdrawalNetwork        uint64 `json:"operatorFeeVaultWithdrawalNetwork"`
	GovernanceTokenOwner                     string `json:"governanceTokenOwner"`
	Fork                                     uint64 `json:"fork"`
	DeployCrossL2Inbox                       bool   `json:"deployCrossL2Inbox"`
	EnableGovernance                         bool   `json:"enableGovernance"`
	FundDevAccounts                          bool   `json:"fundDevAccounts"`
	UseRevenueShare                          bool   `json:"useRevenueShare"`
	ChainFeesRecipient                       string `json:"chainFeesRecipient"`
	L1FeesDepositor                          string `json:"l1FeesDepositor"`
	UseCustomGasToken                        bool   `json:"useCustomGasToken"`
	GasPayingTokenName                       string `json:"gasPayingTokenName"`
	GasPayingTokenSymbol                     string `json:"gasPayingTokenSymbol"`
	NativeAssetLiquidityAmount               uint64 `json:"nativeAssetLiquidityAmount"`
	LiquidityControllerOwner                 string `json:"liquidityControllerOwner"`
}

// RunL2GenesisScript runs the L2Genesis script to generate L2 genesis allocations
// This script runs locally without broadcasting and uses vm.dumpState to export the result
func (f *ForgeExecutor) RunL2GenesisScript(ctx context.Context, input *L2GenesisInput, outputPath string, logger *StepLogger) (*ForgeScriptResult, error) {
	startTime := time.Now()

	// Build the ABI-encoded input struct for L2Genesis.Input
	// The struct has many fields, we need to encode them properly
	abiEncodeCmd := exec.CommandContext(ctx, "cast", "abi-encode",
		"f((uint256,uint256,address,address,address,address,address,uint256,uint256,address,uint256,uint256,address,uint256,uint256,address,uint256,uint256,address,uint256,bool,bool,bool,bool,address,address,bool,string,string,uint256,address))",
		fmt.Sprintf("(%d,%d,%s,%s,%s,%s,%s,%d,%d,%s,%d,%d,%s,%d,%d,%s,%d,%d,%s,%d,%t,%t,%t,%t,%s,%s,%t,%s,%s,%d,%s)",
			input.L1ChainID,
			input.L2ChainID,
			input.L1CrossDomainMessengerProxy,
			input.L1StandardBridgeProxy,
			input.L1ERC721BridgeProxy,
			input.OpChainProxyAdminOwner,
			input.SequencerFeeVaultRecipient,
			input.SequencerFeeVaultMinimumWithdrawalAmount,
			input.SequencerFeeVaultWithdrawalNetwork,
			input.BaseFeeVaultRecipient,
			input.BaseFeeVaultMinimumWithdrawalAmount,
			input.BaseFeeVaultWithdrawalNetwork,
			input.L1FeeVaultRecipient,
			input.L1FeeVaultMinimumWithdrawalAmount,
			input.L1FeeVaultWithdrawalNetwork,
			input.OperatorFeeVaultRecipient,
			input.OperatorFeeVaultMinimumWithdrawalAmount,
			input.OperatorFeeVaultWithdrawalNetwork,
			input.GovernanceTokenOwner,
			input.Fork,
			input.DeployCrossL2Inbox,
			input.EnableGovernance,
			input.FundDevAccounts,
			input.UseRevenueShare,
			input.ChainFeesRecipient,
			input.L1FeesDepositor,
			input.UseCustomGasToken,
			input.GasPayingTokenName,
			input.GasPayingTokenSymbol,
			input.NativeAssetLiquidityAmount,
			input.LiquidityControllerOwner,
		),
	)
	encodedInputBytes, err := abiEncodeCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to ABI-encode L2Genesis input: %w", err)
	}
	encodedInput := strings.TrimSpace(string(encodedInputBytes))

	// Build forge command - note: no --broadcast, --rpc-url, --legacy, or --slow
	// because this script runs locally in a simulated environment
	args := []string{
		"script",
		"scripts/L2Genesis.s.sol:L2Genesis",
		"--sig", "runWithStateDump(bytes,string)",
		encodedInput,
		outputPath,
		"-vvvv", // Verbose output for debugging
	}

	cmd := exec.CommandContext(ctx, "forge", args...)
	cmd.Dir = f.contractsDir

	// Log command being executed
	cmdStr := fmt.Sprintf("forge script scripts/L2Genesis.s.sol:L2Genesis --sig runWithStateDump(...) [encoded input] %s", outputPath)
	logger.Printf("=== Executing: %s ===\n", cmdStr)
	logger.Printf("=== Working directory: %s ===\n", f.contractsDir)
	logger.Printf("=== Started at: %s ===\n\n", time.Now().Format(time.RFC3339))

	// Capture both stdout and stderr
	var outputBuffer bytes.Buffer
	multiWriter := io.MultiWriter(&outputBuffer, logger)
	cmd.Stdout = multiWriter
	cmd.Stderr = multiWriter

	// Run the command
	err = cmd.Run()
	duration := time.Since(startTime)

	result := &ForgeScriptResult{
		Success:  err == nil,
		Output:   outputBuffer.String(),
		Duration: duration,
	}

	logger.Printf("\n=== Completed in %.1fs (success=%v) ===\n", duration.Seconds(), result.Success)

	if err != nil {
		return result, fmt.Errorf("L2Genesis script failed: %w", err)
	}

	return result, nil
}

// findBroadcastDir finds the broadcast directory for a script
func (f *ForgeExecutor) findBroadcastDir(scriptPath string) string {
	// Extract script file name from path
	// e.g., "scripts/deploy/DeploySuperchain.s.sol:DeploySuperchain" -> "DeploySuperchain.s.sol"
	scriptName := scriptPath

	// Remove contract name suffix if present (e.g., ":DeploySuperchain")
	if idx := strings.Index(scriptName, ":"); idx != -1 {
		scriptName = scriptName[:idx]
	}

	// Get just the filename
	scriptName = filepath.Base(scriptName)

	return filepath.Join(f.cfg.BroadcastDir(), scriptName, fmt.Sprintf("%d", f.cfg.L1ChainID))
}

// ParseBroadcastJSON parses the latest broadcast JSON to extract deployed addresses
func (f *ForgeExecutor) ParseBroadcastJSON(broadcastDir string) (map[string]interface{}, error) {
	// Try run-latest.json first (the default)
	broadcastPath := filepath.Join(broadcastDir, "run-latest.json")

	if _, err := os.Stat(broadcastPath); os.IsNotExist(err) {
		// run-latest.json doesn't exist, look for any *-latest.json file
		// This handles cases like runWithBytes-latest.json when using custom signatures
		matches, globErr := filepath.Glob(filepath.Join(broadcastDir, "*-latest.json"))
		if globErr != nil {
			return nil, fmt.Errorf("failed to glob broadcast files: %w", globErr)
		}

		if len(matches) == 0 {
			return nil, fmt.Errorf("no broadcast files found in %s", broadcastDir)
		}

		// If multiple matches, use the most recently modified one
		var latestPath string
		var latestTime time.Time
		for _, match := range matches {
			info, statErr := os.Stat(match)
			if statErr != nil {
				continue
			}
			if latestPath == "" || info.ModTime().After(latestTime) {
				latestPath = match
				latestTime = info.ModTime()
			}
		}

		if latestPath == "" {
			return nil, fmt.Errorf("no readable broadcast files found in %s", broadcastDir)
		}

		broadcastPath = latestPath
	}

	data, err := os.ReadFile(broadcastPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read broadcast file %s: %w", broadcastPath, err)
	}

	var broadcast map[string]interface{}
	if err := json.Unmarshal(data, &broadcast); err != nil {
		return nil, fmt.Errorf("failed to parse broadcast JSON: %w", err)
	}

	return broadcast, nil
}

// ExtractContractAddress extracts a contract address from broadcast JSON by contract name
func ExtractContractAddress(broadcast map[string]interface{}, contractName string) (string, error) {
	transactions, ok := broadcast["transactions"].([]interface{})
	if !ok {
		return "", fmt.Errorf("no transactions found in broadcast")
	}

	for _, tx := range transactions {
		txMap, ok := tx.(map[string]interface{})
		if !ok {
			continue
		}

		// Check if this transaction deployed the contract we're looking for
		name, _ := txMap["contractName"].(string)
		if name == contractName {
			if addr, ok := txMap["contractAddress"].(string); ok {
				return addr, nil
			}
		}
	}

	return "", fmt.Errorf("contract %s not found in broadcast", contractName)
}

// ExtractAllContractAddresses extracts all deployed contract addresses from broadcast JSON
func ExtractAllContractAddresses(broadcast map[string]interface{}) (map[string]string, error) {
	addresses := make(map[string]string)

	transactions, ok := broadcast["transactions"].([]interface{})
	if !ok {
		return nil, fmt.Errorf("no transactions found in broadcast")
	}

	for _, tx := range transactions {
		txMap, ok := tx.(map[string]interface{})
		if !ok {
			continue
		}

		txType, _ := txMap["transactionType"].(string)
		if txType != "CREATE" && txType != "CREATE2" {
			continue
		}

		name, _ := txMap["contractName"].(string)
		addr, _ := txMap["contractAddress"].(string)

		if name != "" && addr != "" {
			addresses[name] = addr
		}
	}

	return addresses, nil
}

// ExtractOPChainAddressesFromReturns extracts OP Chain addresses from the broadcast returns field
// The returns field contains a tuple of addresses in the order defined by DeployOPChain.Output struct
func ExtractOPChainAddressesFromReturns(broadcast map[string]interface{}) (map[string]string, error) {
	addresses := make(map[string]string)

	returns, ok := broadcast["returns"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("no returns found in broadcast")
	}

	output, ok := returns["output_"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("no output_ found in returns")
	}

	value, ok := output["value"].(string)
	if !ok {
		return nil, fmt.Errorf("no value found in output_")
	}

	// Parse the tuple of addresses: "(addr1, addr2, ...)"
	// Remove parentheses and split by comma
	value = strings.TrimPrefix(value, "(")
	value = strings.TrimSuffix(value, ")")
	parts := strings.Split(value, ", ")

	// The order matches DeployOPChain.Output struct:
	// 1. opChainProxyAdmin
	// 2. addressManager
	// 3. l1ERC721BridgeProxy
	// 4. systemConfigProxy
	// 5. optimismMintableERC20FactoryProxy
	// 6. l1StandardBridgeProxy
	// 7. l1CrossDomainMessengerProxy
	// 8. optimismPortalProxy
	// 9. ethLockboxProxy
	// 10. disputeGameFactoryProxy
	// 11. anchorStateRegistryProxy
	// 12. faultDisputeGame
	// 13. permissionedDisputeGame
	// 14. delayedWETHPermissionedGameProxy
	// 15. delayedWETHPermissionlessGameProxy

	fieldNames := []string{
		"ProxyAdmin",
		"AddressManager",
		"L1ERC721BridgeProxy",
		"SystemConfigProxy",
		"OptimismMintableERC20FactoryProxy",
		"L1StandardBridgeProxy",
		"L1CrossDomainMessengerProxy",
		"OptimismPortalProxy",
		"EthLockboxProxy",
		"DisputeGameFactoryProxy",
		"AnchorStateRegistryProxy",
		"FaultDisputeGame",
		"PermissionedDisputeGame",
		"DelayedWETHPermissionedGameProxy",
		"DelayedWETHPermissionlessGameProxy",
	}

	if len(parts) < len(fieldNames) {
		return nil, fmt.Errorf("expected %d addresses in returns, got %d", len(fieldNames), len(parts))
	}

	for i, name := range fieldNames {
		addr := strings.TrimSpace(parts[i])
		if addr != "" && addr != "0x0000000000000000000000000000000000000000" {
			addresses[name] = addr
		}
	}

	return addresses, nil
}

// DeploySuperchainInput holds configuration for superchain deployment
type DeploySuperchainInput struct {
	ProxyAdminOwner            string `json:"proxyAdminOwner"`
	ProtocolVersionsOwner      string `json:"protocolVersionsOwner"`
	Guardian                   string `json:"guardian"`
	Paused                     bool   `json:"paused"`
	RequiredProtocolVersion    string `json:"requiredProtocolVersion"`
	RecommendedProtocolVersion string `json:"recommendedProtocolVersion"`
}

// WriteInputJSON writes input configuration to a JSON file
func WriteInputJSON(path string, input interface{}) error {
	data, err := json.MarshalIndent(input, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal input: %w", err)
	}

	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("failed to write input file: %w", err)
	}

	return nil
}

// DeployImplementationsInput holds configuration for implementations deployment
type DeployImplementationsInput struct {
	WithdrawalDelaySeconds          uint64 `json:"withdrawalDelaySeconds"`
	MinProposalSizeBytes            uint64 `json:"minProposalSizeBytes"`
	ChallengePeriodSeconds          uint64 `json:"challengePeriodSeconds"`
	ProofMaturityDelaySeconds       uint64 `json:"proofMaturityDelaySeconds"`
	DisputeGameFinalityDelaySeconds uint64 `json:"disputeGameFinalityDelaySeconds"`
	MipsVersion                     uint64 `json:"mipsVersion"`
	L1ContractsRelease              string `json:"l1ContractsRelease"`
	SuperchainConfigProxy           string `json:"superchainConfigProxy"`
	ProtocolVersionsProxy           string `json:"protocolVersionsProxy"`
	UseInterop                      bool   `json:"useInterop"`
	StandardVersionsToml            string `json:"standardVersionsToml,omitempty"`
}

// DeployOPChainInput holds configuration for OP chain deployment
type DeployOPChainInput struct {
	OpChainProxyAdminOwner  string `json:"opChainProxyAdminOwner"`
	SystemConfigOwner       string `json:"systemConfigOwner"`
	Batcher                 string `json:"batcher"`
	UnsafeBlockSigner       string `json:"unsafeBlockSigner"`
	Proposer                string `json:"proposer"`
	Challenger              string `json:"challenger"`
	BasefeeScalar           uint64 `json:"basefeeScalar"`
	BlobBasefeeScalar       uint64 `json:"blobBasefeeScalar"`
	L2ChainId               uint64 `json:"l2ChainId"`
	Opcm                    string `json:"opcm"`
	SaltMixer               string `json:"saltMixer"`
	GasLimit                uint64 `json:"gasLimit"`
	DisputeGameType         uint32 `json:"disputeGameType"`
	DisputeAbsolutePrestate string `json:"disputeAbsolutePrestate"`
	DisputeMaxGameDepth     uint64 `json:"disputeMaxGameDepth"`
	DisputeSplitDepth       uint64 `json:"disputeSplitDepth"`
	DisputeClockExtension   uint64 `json:"disputeClockExtension"`
	DisputeMaxClockDuration uint64 `json:"disputeMaxClockDuration"`
}
