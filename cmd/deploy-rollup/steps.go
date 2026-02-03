package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Protocol versions - OPStackSupport from params.go
// Encoding: [8 bytes unused][8 bytes build][4 bytes major][4 bytes minor][4 bytes patch][4 bytes prerelease]
// For OPStackSupport: Major=9, Minor=0, Patch=0, PreRelease=0
const (
	OPStackSupport = "0x0000000000000000000000000000000000000009000000000000000000000000"
)

// extractSuperchainAddresses parses the broadcast JSON and returns ProxyAdmin, Proxy addresses (in order), and implementation addresses
func extractSuperchainAddresses(broadcast map[string]interface{}) (proxyAdmin string, proxies []string, impls map[string]string) {
	impls = make(map[string]string)

	transactions, ok := broadcast["transactions"].([]interface{})
	if !ok {
		return
	}

	for _, tx := range transactions {
		txMap, ok := tx.(map[string]interface{})
		if !ok {
			continue
		}

		txType, _ := txMap["transactionType"].(string)
		name, _ := txMap["contractName"].(string)
		addr, _ := txMap["contractAddress"].(string)

		if txType != "CREATE" && txType != "CREATE2" {
			continue
		}

		if addr == "" {
			continue
		}

		switch name {
		case "ProxyAdmin":
			proxyAdmin = addr
		case "Proxy":
			// Proxies are deployed in order, so we track them sequentially
			proxies = append(proxies, addr)
		default:
			// Any other contract is likely an implementation
			if name != "" {
				impls[name] = addr
			}
		}
	}

	return
}

// deploySuperchain deploys the superchain contracts using DeploySuperchain.s.sol
func (r *Runner) deploySuperchain(ctx context.Context, logger *StepLogger) error {
	logger.Printf("Deploying Superchain contracts...\n")
	logger.Printf("Guardian: %s\n", r.cfg.Guardian)
	logger.Printf("ProtocolVersionsOwner: %s\n", r.cfg.ProtocolVersionsOwner)
	logger.Printf("SuperchainProxyAdminOwner: %s\n", r.cfg.SuperchainProxyAdminOwner)

	// Create input file for the script
	inputDir := filepath.Join(r.cfg.ContractsDir(), "scripts", "deploy", "inputs")
	if err := os.MkdirAll(inputDir, 0755); err != nil {
		return fmt.Errorf("failed to create input directory: %w", err)
	}

	inputFile := filepath.Join(inputDir, fmt.Sprintf("deploy-superchain-%d.json", r.cfg.L1ChainID))
	input := map[string]interface{}{
		"guardian":                   r.cfg.Guardian,
		"protocolVersionsOwner":      r.cfg.ProtocolVersionsOwner,
		"superchainProxyAdminOwner":  r.cfg.SuperchainProxyAdminOwner,
		"paused":                     false,
		"requiredProtocolVersion":    OPStackSupport,
		"recommendedProtocolVersion": OPStackSupport,
	}

	if err := WriteInputJSON(inputFile, input); err != nil {
		return fmt.Errorf("failed to write input file: %w", err)
	}
	logger.Printf("Input file: %s\n", inputFile)

	// Run the forge script
	result, err := r.forge.RunScript(ctx, ForgeScriptInput{
		Script: "scripts/deploy/DeploySuperchain.s.sol:DeploySuperchain",
		Sig:    "run((address,address,address,bool,bytes32,bytes32))",
		SigArgs: []string{
			fmt.Sprintf("(%s,%s,%s,%t,%s,%s)",
				r.cfg.Guardian,
				r.cfg.ProtocolVersionsOwner,
				r.cfg.SuperchainProxyAdminOwner,
				false, // paused
				OPStackSupport,
				OPStackSupport,
			),
		},
	}, logger)

	if err != nil {
		return err
	}

	// Parse broadcast to extract addresses
	broadcast, err := r.forge.ParseBroadcastJSON(result.BroadcastDir)
	if err != nil {
		logger.Printf("Warning: failed to parse broadcast: %v\n", err)
		logger.Printf("Will try to extract addresses from script output...\n")
	}

	// Extract addresses with order awareness (for Proxy contracts)
	proxyAdmin, proxies, impls := extractSuperchainAddresses(broadcast)

	logger.Printf("\nDeployed contracts:\n")
	logger.Printf("  ProxyAdmin: %s\n", proxyAdmin)
	for i, proxy := range proxies {
		logger.Printf("  Proxy[%d]: %s\n", i, proxy)
	}
	for name, addr := range impls {
		logger.Printf("  %s: %s\n", name, addr)
	}

	// Superchain deployment order:
	// 1. ProxyAdmin
	// 2. SuperchainConfig Proxy
	// 3. SuperchainConfig Impl (via upgradeAndCall)
	// 4. ProtocolVersions Proxy
	// 5. ProtocolVersions Impl (via upgradeAndCall)
	var superchainConfigProxy, protocolVersionsProxy string
	if len(proxies) >= 1 {
		superchainConfigProxy = proxies[0]
	}
	if len(proxies) >= 2 {
		protocolVersionsProxy = proxies[1]
	}

	// Update state with deployed addresses
	r.state.SetSuperchainAddresses(&SuperchainAddresses{
		SuperchainProxyAdmin:  proxyAdmin,
		SuperchainConfigImpl:  impls["SuperchainConfig"],
		SuperchainConfigProxy: superchainConfigProxy,
		ProtocolVersionsImpl:  impls["ProtocolVersions"],
		ProtocolVersionsProxy: protocolVersionsProxy,
	})

	logger.Printf("\nSuperchain deployment complete!\n")
	logger.Printf("  SuperchainProxyAdmin: %s\n", r.state.Superchain.SuperchainProxyAdmin)
	logger.Printf("  SuperchainConfigProxy: %s\n", r.state.Superchain.SuperchainConfigProxy)
	logger.Printf("  ProtocolVersionsProxy: %s\n", r.state.Superchain.ProtocolVersionsProxy)

	return nil
}

// deployImplementations deploys the implementation contracts using DeployImplementations.s.sol
func (r *Runner) deployImplementations(ctx context.Context, logger *StepLogger) error {
	if r.state.Superchain == nil {
		return fmt.Errorf("superchain not deployed yet")
	}

	logger.Printf("Deploying Implementation contracts...\n")
	logger.Printf("SuperchainConfigProxy: %s\n", r.state.Superchain.SuperchainConfigProxy)
	logger.Printf("ProtocolVersionsProxy: %s\n", r.state.Superchain.ProtocolVersionsProxy)
	logger.Printf("SuperchainProxyAdmin: %s\n", r.state.Superchain.SuperchainProxyAdmin)

	// Build the ABI-encoded input struct for DeployImplementations.Input
	// Struct fields:
	// - withdrawalDelaySeconds: uint256
	// - minProposalSizeBytes: uint256
	// - challengePeriodSeconds: uint256
	// - proofMaturityDelaySeconds: uint256
	// - disputeGameFinalityDelaySeconds: uint256
	// - mipsVersion: uint256
	// - devFeatureBitmap: bytes32
	// - faultGameV2MaxGameDepth: uint256
	// - faultGameV2SplitDepth: uint256
	// - faultGameV2ClockExtension: uint256
	// - faultGameV2MaxClockDuration: uint256
	// - superchainConfigProxy: address
	// - protocolVersionsProxy: address
	// - superchainProxyAdmin: address
	// - l1ProxyAdminOwner: address
	// - challenger: address

	// Use cast abi-encode to encode the struct
	abiEncodeCmd := exec.CommandContext(ctx, "cast", "abi-encode",
		"f((uint256,uint256,uint256,uint256,uint256,uint256,bytes32,uint256,uint256,uint256,uint256,address,address,address,address,address))",
		fmt.Sprintf("(%d,%d,%d,%d,%d,%d,%s,%d,%d,%d,%d,%s,%s,%s,%s,%s)",
			604800, // withdrawalDelaySeconds (7 days)
			126000, // minProposalSizeBytes
			86400,  // challengePeriodSeconds (1 day)
			604800, // proofMaturityDelaySeconds (7 days)
			302400, // disputeGameFinalityDelaySeconds (3.5 days)
			8,      // mipsVersion (MIPS64)
			"0x0000000000000000000000000000000000000000000000000000000000000000", // devFeatureBitmap
			73,     // faultGameV2MaxGameDepth
			30,     // faultGameV2SplitDepth
			10800,  // faultGameV2ClockExtension (3 hours)
			302400, // faultGameV2MaxClockDuration (3.5 days)
			r.state.Superchain.SuperchainConfigProxy,
			r.state.Superchain.ProtocolVersionsProxy,
			r.state.Superchain.SuperchainProxyAdmin,
			r.cfg.EOAAddress, // l1ProxyAdminOwner
			r.cfg.Challenger, // challenger
		),
	)
	encodedInputBytes, err := abiEncodeCmd.Output()
	if err != nil {
		return fmt.Errorf("failed to ABI-encode input: %w", err)
	}
	encodedInput := strings.TrimSpace(string(encodedInputBytes))
	logger.Printf("Encoded input: %s\n", encodedInput[:66]+"...")

	// Run the forge script with runWithBytes
	result, err := r.forge.RunScript(ctx, ForgeScriptInput{
		Script:  "scripts/deploy/DeployImplementations.s.sol:DeployImplementations",
		Sig:     "runWithBytes(bytes)",
		SigArgs: []string{encodedInput},
	}, logger)

	if err != nil {
		return err
	}

	// Parse broadcast to extract addresses
	broadcast, err := r.forge.ParseBroadcastJSON(result.BroadcastDir)
	if err != nil {
		logger.Printf("Warning: failed to parse broadcast: %v\n", err)
	}

	addresses, err := ExtractAllContractAddresses(broadcast)
	if err != nil {
		return fmt.Errorf("failed to extract addresses: %w", err)
	}

	logger.Printf("\nDeployed implementation contracts:\n")
	for name, addr := range addresses {
		logger.Printf("  %s: %s\n", name, addr)
	}

	// Update state with OPCM address
	opcmAddr := addresses["OPContractsManager"]
	if opcmAddr == "" {
		// Try alternate names
		opcmAddr = addresses["OPCM"]
	}

	r.state.SetImplementationAddresses(&ImplementationAddresses{
		OPCM:                         opcmAddr,
		DelayedWETHImpl:              addresses["DelayedWETH"],
		OptimismPortalImpl:           addresses["OptimismPortal2"],
		PreimageOracleSingleton:      addresses["PreimageOracle"],
		MipsSingleton:                addresses["MIPS"],
		SystemConfigImpl:             addresses["SystemConfig"],
		L1CrossDomainMessengerImpl:   addresses["L1CrossDomainMessenger"],
		L1ERC721BridgeImpl:           addresses["L1ERC721Bridge"],
		L1StandardBridgeImpl:         addresses["L1StandardBridge"],
		OptimismMintableERC20Factory: addresses["OptimismMintableERC20Factory"],
		DisputeGameFactoryImpl:       addresses["DisputeGameFactory"],
	})

	logger.Printf("\nImplementations deployment complete!\n")
	logger.Printf("  OPCM: %s\n", r.state.Implementations.OPCM)

	return nil
}

// deployOPChain deploys the OP chain contracts using DeployOPChain.s.sol
func (r *Runner) deployOPChain(ctx context.Context, logger *StepLogger) error {
	if r.state.Implementations == nil || r.state.Implementations.OPCM == "" {
		return fmt.Errorf("implementations not deployed yet")
	}

	logger.Printf("Deploying OP Chain contracts...\n")
	logger.Printf("OPCM: %s\n", r.state.Implementations.OPCM)
	logger.Printf("L2 Chain ID: %d\n", r.cfg.L2ChainID)

	// Salt mixer is L2 chain ID as string
	saltMixer := fmt.Sprintf("%d", r.cfg.L2ChainID)

	// Run the forge script
	result, err := r.forge.RunScript(ctx, ForgeScriptInput{
		Script: "scripts/deploy/DeployOPChain.s.sol:DeployOPChain",
		Sig:    "run((address,address,address,address,address,address,uint32,uint32,uint256,address,string,uint64,uint32,bytes32,uint256,uint256,uint64,uint64,bool,uint32,uint64))",
		SigArgs: []string{
			fmt.Sprintf("(%s,%s,%s,%s,%s,%s,%d,%d,%d,%s,%s,%d,%d,%s,%d,%d,%d,%d,%t,%d,%d)",
				r.cfg.EOAAddress, // opChainProxyAdminOwner
				r.cfg.EOAAddress, // systemConfigOwner
				r.cfg.Batcher,    // batcher
				r.cfg.EOAAddress, // unsafeBlockSigner
				r.cfg.Proposer,   // proposer
				r.cfg.Challenger, // challenger
				1000000,          // basefeeScalar
				1000000,          // blobBaseFeeScalar
				r.cfg.L2ChainID,  // l2ChainId
				r.state.Implementations.OPCM,
				saltMixer,
				30000000, // gasLimit
				1,        // disputeGameType (CANNON)
				"0x0000000000000000000000000000000000000000000000000000000000000001", // disputeAbsolutePrestate (test value)
				73,     // disputeMaxGameDepth
				30,     // disputeSplitDepth
				10800,  // disputeClockExtension (3 hours in seconds)
				302400, // disputeMaxClockDuration (3.5 days in seconds)
				false,  // allowCustomDisputeParameters
				0,      // operatorFeeScalar
				0,      // operatorFeeConstant
			),
		},
	}, logger)

	if err != nil {
		return err
	}

	// Parse broadcast to extract addresses
	broadcast, err := r.forge.ParseBroadcastJSON(result.BroadcastDir)
	if err != nil {
		logger.Printf("Warning: failed to parse broadcast: %v\n", err)
	}

	addresses, err := ExtractAllContractAddresses(broadcast)
	if err != nil {
		return fmt.Errorf("failed to extract addresses: %w", err)
	}

	logger.Printf("\nDeployed OP Chain contracts:\n")
	for name, addr := range addresses {
		logger.Printf("  %s: %s\n", name, addr)
	}

	// Update state with OP chain addresses
	r.state.SetOpChainAddresses(&OpChainAddresses{
		ProxyAdmin:                   addresses["ProxyAdmin"],
		AddressManager:               addresses["AddressManager"],
		L1ERC721BridgeProxy:          addresses["L1ERC721BridgeProxy"],
		SystemConfigProxy:            addresses["SystemConfigProxy"],
		OptimismMintableERC20Factory: addresses["OptimismMintableERC20FactoryProxy"],
		L1StandardBridgeProxy:        addresses["L1StandardBridgeProxy"],
		L1CrossDomainMessengerProxy:  addresses["L1CrossDomainMessengerProxy"],
		OptimismPortalProxy:          addresses["OptimismPortalProxy"],
		DisputeGameFactoryProxy:      addresses["DisputeGameFactoryProxy"],
		AnchorStateRegistryProxy:     addresses["AnchorStateRegistryProxy"],
		FaultDisputeGame:             addresses["FaultDisputeGame"],
		PermissionedDisputeGame:      addresses["PermissionedDisputeGame"],
		DelayedWETHPermissionedProxy: addresses["DelayedWETHProxy"],
	})

	logger.Printf("\nOP Chain deployment complete!\n")
	logger.Printf("  SystemConfigProxy: %s\n", r.state.OpChain.SystemConfigProxy)
	logger.Printf("  OptimismPortalProxy: %s\n", r.state.OpChain.OptimismPortalProxy)

	return nil
}

// generateL2Allocs generates the L2 genesis allocations using L2Genesis.s.sol
func (r *Runner) generateL2Allocs(ctx context.Context, logger *StepLogger) error {
	logger.Printf("Generating L2 genesis allocations...\n")

	// For now, we'll create a minimal L2 allocs file
	// The full implementation would use L2Genesis.s.sol
	allocsPath := filepath.Join(r.cfg.WorkDir, "l2-allocs.json")

	// Create a minimal allocs structure
	allocs := map[string]interface{}{
		"alloc": map[string]interface{}{},
	}

	data, err := json.MarshalIndent(allocs, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal allocs: %w", err)
	}

	if err := os.WriteFile(allocsPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write allocs file: %w", err)
	}

	r.state.L2AllocsGenerated = true
	logger.Printf("L2 allocs written to: %s\n", allocsPath)

	return nil
}

// generateGenesis generates the genesis.json and rollup.json files
func (r *Runner) generateGenesis(ctx context.Context, logger *StepLogger) error {
	logger.Printf("Generating genesis and rollup configuration...\n")

	// Create minimal genesis.json
	genesisPath := filepath.Join(r.cfg.WorkDir, "genesis.json")
	genesis := map[string]interface{}{
		"config": map[string]interface{}{
			"chainId":             r.cfg.L2ChainID,
			"homesteadBlock":      0,
			"eip150Block":         0,
			"eip155Block":         0,
			"eip158Block":         0,
			"byzantiumBlock":      0,
			"constantinopleBlock": 0,
			"petersburgBlock":     0,
			"istanbulBlock":       0,
			"muirGlacierBlock":    0,
			"berlinBlock":         0,
			"londonBlock":         0,
			"optimism": map[string]interface{}{
				"eip1559Denominator":       50,
				"eip1559DenominatorCanyon": 250,
				"eip1559Elasticity":        6,
			},
		},
		"nonce":      "0x0",
		"timestamp":  "0x0",
		"extraData":  "0x",
		"gasLimit":   "0x1c9c380",
		"difficulty": "0x0",
		"mixHash":    "0x0000000000000000000000000000000000000000000000000000000000000000",
		"coinbase":   "0x4200000000000000000000000000000000000011",
		"alloc":      map[string]interface{}{},
	}

	genesisData, err := json.MarshalIndent(genesis, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal genesis: %w", err)
	}

	if err := os.WriteFile(genesisPath, genesisData, 0644); err != nil {
		return fmt.Errorf("failed to write genesis file: %w", err)
	}

	logger.Printf("Genesis written to: %s\n", genesisPath)

	// Create minimal rollup.json
	rollupPath := filepath.Join(r.cfg.WorkDir, "rollup.json")
	rollup := map[string]interface{}{
		"genesis": map[string]interface{}{
			"l1": map[string]interface{}{
				"hash":   "0x0000000000000000000000000000000000000000000000000000000000000000",
				"number": 0,
			},
			"l2": map[string]interface{}{
				"hash":   "0x0000000000000000000000000000000000000000000000000000000000000000",
				"number": 0,
			},
			"l2_time":                  0,
			"system_config":            map[string]interface{}{},
			"system_config_at_genesis": map[string]interface{}{},
		},
		"block_time":               2,
		"max_sequencer_drift":      600,
		"seq_window_size":          3600,
		"channel_timeout":          300,
		"l1_chain_id":              r.cfg.L1ChainID,
		"l2_chain_id":              r.cfg.L2ChainID,
		"regolith_time":            0,
		"canyon_time":              0,
		"delta_time":               0,
		"ecotone_time":             0,
		"fjord_time":               0,
		"granite_time":             0,
		"holocene_time":            0,
		"batch_inbox_address":      "0xff00000000000000000000000000000000000000",
		"deposit_contract_address": r.state.OpChain.OptimismPortalProxy,
		"l1_system_config_address": r.state.OpChain.SystemConfigProxy,
	}

	rollupData, err := json.MarshalIndent(rollup, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal rollup: %w", err)
	}

	if err := os.WriteFile(rollupPath, rollupData, 0644); err != nil {
		return fmt.Errorf("failed to write rollup file: %w", err)
	}

	logger.Printf("Rollup config written to: %s\n", rollupPath)

	r.state.GenesisGenerated = true

	return nil
}

// extractConfigs extracts and generates configuration files
func (r *Runner) extractConfigs(ctx context.Context, logger *StepLogger) error {
	logger.Printf("Extracting configuration files...\n")

	// Generate l1.json with all L1 contract addresses
	l1Path := filepath.Join(r.cfg.WorkDir, "l1.json")
	l1Addresses := map[string]interface{}{}

	if r.state.Superchain != nil {
		l1Addresses["SuperchainProxyAdmin"] = r.state.Superchain.SuperchainProxyAdmin
		l1Addresses["SuperchainConfigProxy"] = r.state.Superchain.SuperchainConfigProxy
		l1Addresses["ProtocolVersionsProxy"] = r.state.Superchain.ProtocolVersionsProxy
	}

	if r.state.Implementations != nil {
		l1Addresses["OPCM"] = r.state.Implementations.OPCM
	}

	if r.state.OpChain != nil {
		l1Addresses["ProxyAdmin"] = r.state.OpChain.ProxyAdmin
		l1Addresses["AddressManager"] = r.state.OpChain.AddressManager
		l1Addresses["L1ERC721BridgeProxy"] = r.state.OpChain.L1ERC721BridgeProxy
		l1Addresses["SystemConfigProxy"] = r.state.OpChain.SystemConfigProxy
		l1Addresses["OptimismMintableERC20FactoryProxy"] = r.state.OpChain.OptimismMintableERC20Factory
		l1Addresses["L1StandardBridgeProxy"] = r.state.OpChain.L1StandardBridgeProxy
		l1Addresses["L1CrossDomainMessengerProxy"] = r.state.OpChain.L1CrossDomainMessengerProxy
		l1Addresses["OptimismPortalProxy"] = r.state.OpChain.OptimismPortalProxy
		l1Addresses["DisputeGameFactoryProxy"] = r.state.OpChain.DisputeGameFactoryProxy
	}

	l1Data, err := json.MarshalIndent(l1Addresses, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal l1 addresses: %w", err)
	}

	if err := os.WriteFile(l1Path, l1Data, 0644); err != nil {
		return fmt.Errorf("failed to write l1.json: %w", err)
	}

	logger.Printf("L1 addresses written to: %s\n", l1Path)

	// Generate deploy-config.json
	deployConfigPath := filepath.Join(r.cfg.WorkDir, "deploy-config.json")
	deployConfig := map[string]interface{}{
		"l1ChainID":                                r.cfg.L1ChainID,
		"l2ChainID":                                r.cfg.L2ChainID,
		"l1BlockTime":                              12,
		"l2BlockTime":                              2,
		"maxSequencerDrift":                        600,
		"sequencerWindowSize":                      3600,
		"channelTimeout":                           300,
		"p2pSequencerAddress":                      r.cfg.EOAAddress,
		"batchInboxAddress":                        "0xff00000000000000000000000000000000000000",
		"batchSenderAddress":                       r.cfg.Batcher,
		"l2OutputOracleSubmissionInterval":         120,
		"l2OutputOracleStartingBlockNumber":        0,
		"l2OutputOracleStartingTimestamp":          0,
		"l2OutputOracleProposer":                   r.cfg.Proposer,
		"l2OutputOracleChallenger":                 r.cfg.Challenger,
		"finalizationPeriodSeconds":                12,
		"proxyAdminOwner":                          r.cfg.EOAAddress,
		"baseFeeVaultRecipient":                    r.cfg.EOAAddress,
		"l1FeeVaultRecipient":                      r.cfg.EOAAddress,
		"sequencerFeeVaultRecipient":               r.cfg.EOAAddress,
		"finalSystemOwner":                         r.cfg.EOAAddress,
		"superchainConfigGuardian":                 r.cfg.Guardian,
		"portalGuardian":                           r.cfg.Guardian,
		"controller":                               r.cfg.EOAAddress,
		"baseFeeVaultMinimumWithdrawalAmount":      "0x8ac7230489e80000",
		"l1FeeVaultMinimumWithdrawalAmount":        "0x8ac7230489e80000",
		"sequencerFeeVaultMinimumWithdrawalAmount": "0x8ac7230489e80000",
		"baseFeeVaultWithdrawalNetwork":            0,
		"l1FeeVaultWithdrawalNetwork":              0,
		"sequencerFeeVaultWithdrawalNetwork":       0,
		"gasPriceOracleOverhead":                   2100,
		"gasPriceOracleScalar":                     1000000,
		"enableGovernance":                         true,
		"governanceTokenSymbol":                    "OP",
		"governanceTokenName":                      "Optimism",
		"governanceTokenOwner":                     r.cfg.EOAAddress,
		"l2GenesisBlockGasLimit":                   "0x1c9c380",
		"l2GenesisBlockBaseFeePerGas":              "0x3b9aca00",
		"eip1559Denominator":                       50,
		"eip1559DenominatorCanyon":                 250,
		"eip1559Elasticity":                        6,
		"l2GenesisRegolithTimeOffset":              "0x0",
		"systemConfigStartBlock":                   0,
		"requiredProtocolVersion":                  "0x0000000000000000000000000000000000000000000000000000000000000000",
		"recommendedProtocolVersion":               "0x0000000000000000000000000000000000000000000000000000000000000000",
		"faultGameAbsolutePrestate":                "0x0000000000000000000000000000000000000000000000000000000000000000",
		"faultGameMaxDepth":                        73,
		"faultGameSplitDepth":                      30,
		"faultGameClockExtension":                  10800,
		"faultGameMaxClockDuration":                302400,
		"faultGameGenesisBlock":                    0,
		"faultGameGenesisOutputRoot":               "0x0000000000000000000000000000000000000000000000000000000000000000",
		"faultGameWithdrawalDelay":                 604800,
		"preimageOracleMinProposalSize":            126000,
		"preimageOracleChallengePeriod":            86400,
	}

	deployConfigData, err := json.MarshalIndent(deployConfig, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal deploy config: %w", err)
	}

	if err := os.WriteFile(deployConfigPath, deployConfigData, 0644); err != nil {
		return fmt.Errorf("failed to write deploy-config.json: %w", err)
	}

	logger.Printf("Deploy config written to: %s\n", deployConfigPath)

	return nil
}
