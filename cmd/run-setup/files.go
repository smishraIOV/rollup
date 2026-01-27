package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const zeroAddress = "0x0000000000000000000000000000000000000000"

// updateConfigFiles updates intent.toml and state.json after init
func updateConfigFiles(cfg *Config) error {
	printStep("Updating intent.toml and state.json configuration...")

	// Update intent.toml
	if err := updateIntentFile(cfg); err != nil {
		return fmt.Errorf("failed to update intent.toml: %w", err)
	}

	// Update state.json
	if err := updateStateFile(cfg); err != nil {
		return fmt.Errorf("failed to update state.json: %w", err)
	}

	printStatus("Configuration files updated successfully")
	return nil
}

// updateIntentFile updates intent.toml with EOA addresses replacing zero addresses
func updateIntentFile(cfg *Config) error {
	intentPath := cfg.IntentFilePath()

	content, err := os.ReadFile(intentPath)
	if err != nil {
		return fmt.Errorf("failed to read intent.toml: %w", err)
	}

	// Process line by line, replacing zero addresses except for the chain ID line
	// Also remove the [chains.customGasToken] section if it only contains liquidityControllerOwner
	// (which would cause validation errors since Name and Symbol are required when any field is set)
	lines := strings.Split(string(content), "\n")
	idLinePattern := regexp.MustCompile(`^\s*id\s*=`)
	customGasTokenSectionPattern := regexp.MustCompile(`^\s*\[chains\.customGasToken\]`)
	liquidityControllerOnlyPattern := regexp.MustCompile(`^\s*liquidityControllerOwner\s*=`)

	var newLines []string
	skipCustomGasTokenSection := false

	for i := 0; i < len(lines); i++ {
		line := lines[i]

		// Check if this is the start of a customGasToken section
		if customGasTokenSectionPattern.MatchString(line) {
			// Check if the next non-empty line is only liquidityControllerOwner
			// If so, skip this entire section
			j := i + 1
			hasOnlyLiquidityController := false
			for j < len(lines) {
				nextLine := strings.TrimSpace(lines[j])
				if nextLine == "" {
					j++
					continue
				}
				// If we hit another section or end of file, stop
				if strings.HasPrefix(nextLine, "[") {
					hasOnlyLiquidityController = true
					break
				}
				// Check if this line is the liquidityControllerOwner
				if liquidityControllerOnlyPattern.MatchString(lines[j]) {
					j++
					// Continue to check if there are more fields
					continue
				}
				// Found another field, don't skip the section
				break
			}

			if hasOnlyLiquidityController || (j == len(lines) && i+1 < len(lines) && liquidityControllerOnlyPattern.MatchString(strings.TrimSpace(lines[i+1]))) {
				// Skip this section header and its liquidityControllerOwner line
				skipCustomGasTokenSection = true
				continue
			}
		}

		// Skip lines while in the customGasToken section being removed
		if skipCustomGasTokenSection {
			trimmedLine := strings.TrimSpace(line)
			if trimmedLine == "" {
				continue
			}
			if strings.HasPrefix(trimmedLine, "[") {
				// Hit a new section, stop skipping
				skipCustomGasTokenSection = false
			} else if liquidityControllerOnlyPattern.MatchString(line) {
				// Skip the liquidityControllerOwner line
				continue
			} else {
				// Some other content in customGasToken section, stop skipping
				skipCustomGasTokenSection = false
			}
		}

		// Skip replacement if this is the chain ID line
		if !idLinePattern.MatchString(line) {
			// Replace zero addresses with EOA address
			line = strings.ReplaceAll(line, zeroAddress, cfg.EOAAddress)
		}

		newLines = append(newLines, line)
	}

	newContent := strings.Join(newLines, "\n")

	if err := os.WriteFile(intentPath, []byte(newContent), 0644); err != nil {
		return fmt.Errorf("failed to write intent.toml: %w", err)
	}

	printStatus("Updated intent.toml: replaced zero addresses with %s", cfg.EOAAddress)
	return nil
}

// updateStateFile updates state.json with the create2Salt
func updateStateFile(cfg *Config) error {
	statePath := cfg.StateFilePath()

	content, err := os.ReadFile(statePath)
	if err != nil {
		return fmt.Errorf("failed to read state.json: %w", err)
	}

	var state map[string]interface{}
	if err := json.Unmarshal(content, &state); err != nil {
		return fmt.Errorf("failed to parse state.json: %w", err)
	}

	// Set create2Salt to hex value of L2_CHAIN_ID
	state["create2Salt"] = cfg.L2ChainIDHexPadded()

	newContent, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal state.json: %w", err)
	}

	if err := os.WriteFile(statePath, newContent, 0644); err != nil {
		return fmt.Errorf("failed to write state.json: %w", err)
	}

	printStatus("Updated state.json: create2Salt set to %s", cfg.L2ChainIDHexPadded())
	return nil
}

// extractSuperchainAddresses reads addresses from superchain bootstrap output
func extractSuperchainAddresses(cfg *Config) error {
	printStep("Reading addresses from superchain bootstrap output...")

	outputPath := cfg.SuperchainOutputPath()

	content, err := os.ReadFile(outputPath)
	if err != nil {
		return fmt.Errorf("superchain output file not found: %s", outputPath)
	}

	var output map[string]interface{}
	if err := json.Unmarshal(content, &output); err != nil {
		return fmt.Errorf("failed to parse superchain output: %w", err)
	}

	// Extract addresses
	protocolVersionsProxy, ok := output["protocolVersionsProxyAddress"].(string)
	if !ok || protocolVersionsProxy == "" {
		return fmt.Errorf("failed to extract protocolVersionsProxyAddress from superchain output")
	}

	superchainConfigProxy, ok := output["superchainConfigProxyAddress"].(string)
	if !ok || superchainConfigProxy == "" {
		return fmt.Errorf("failed to extract superchainConfigProxyAddress from superchain output")
	}

	superchainProxyAdmin, ok := output["proxyAdminAddress"].(string)
	if !ok || superchainProxyAdmin == "" {
		return fmt.Errorf("failed to extract proxyAdminAddress from superchain output")
	}

	// Store in config
	cfg.ProtocolVersionsProxy = protocolVersionsProxy
	cfg.SuperchainConfigProxy = superchainConfigProxy
	cfg.SuperchainProxyAdmin = superchainProxyAdmin

	printStatus("Extracted addresses:")
	printStatus("  PROTOCOL_VERSIONS_PROXY: %s", cfg.ProtocolVersionsProxy)
	printStatus("  SUPERCHAIN_CONFIG_PROXY: %s", cfg.SuperchainConfigProxy)
	printStatus("  SUPERCHAIN_PROXY_ADMIN: %s", cfg.SuperchainProxyAdmin)

	cfg.LogToMaster("Extracted addresses from superchain bootstrap:")
	cfg.LogToMaster("  PROTOCOL_VERSIONS_PROXY: %s", cfg.ProtocolVersionsProxy)
	cfg.LogToMaster("  SUPERCHAIN_CONFIG_PROXY: %s", cfg.SuperchainConfigProxy)
	cfg.LogToMaster("  SUPERCHAIN_PROXY_ADMIN: %s", cfg.SuperchainProxyAdmin)

	return nil
}
