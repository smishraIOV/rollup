package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ethereum-optimism/optimism/op-deployer/pkg/deployer"
	"github.com/urfave/cli/v2"
)

// Config holds all configuration for the setup process
type Config struct {
	// Chain configuration
	L1ChainID   int
	L2ChainID   int
	L1ChainType deployer.L1ChainType
	RPCURL      string

	// Credentials
	PrivateKey string
	EOAAddress string

	// Role addresses (default to EOAAddress)
	SuperchainProxyAdminOwner string
	ProtocolVersionsOwner     string
	Guardian                  string
	UpgradeController         string
	Challenger                string

	// Extracted addresses (populated during run)
	ProtocolVersionsProxy string
	SuperchainConfigProxy string
	SuperchainProxyAdmin  string

	// Paths
	WorkspaceFolder string
	WorkDir         string

	// Funding options
	FunderPrivateKey string
	FundAmount       string
	MinBalance       string

	// Options
	DeployCREATE2    bool
	SkipBuild        bool
	Verbose          bool
	ForceRedeploy    bool
	ArtifactsLocator string
	Resume           bool

	// Internal
	masterLogFile *os.File
}

// NewConfigFromCLI creates a Config from CLI context
func NewConfigFromCLI(cliCtx *cli.Context) (*Config, error) {
	// Get workspace folder - find the rollup root by looking for go.mod
	workspaceFolder, err := findWorkspaceRoot()
	if err != nil {
		return nil, fmt.Errorf("failed to find workspace root: %w", err)
	}

	// Validate RPC URL
	rpcURL := cliCtx.String("rpc-url")
	if !regexp.MustCompile(`^https?://`).MatchString(rpcURL) {
		return nil, fmt.Errorf("RPC_URL must start with http:// or https://, got: %s", rpcURL)
	}

	// Ensure private key has proper format (normalize to without 0x prefix for storage)
	privateKey := cliCtx.String("private-key")
	privateKey = strings.TrimPrefix(privateKey, "0x")

	eoaAddress := cliCtx.String("eoa-address")

	// Build work directory path
	workDir := cliCtx.String("workdir")
	if workDir == "" {
		dateToday := time.Now().Format("02_01_2006")
		folderName := fmt.Sprintf("%d_%s_%d", cliCtx.Int("l1-chain-id"), dateToday, cliCtx.Int("l2-chain-id"))
		workDir = filepath.Join(workspaceFolder, folderName)
	}

	// Parse L1 chain type
	l1ChainType, err := deployer.ParseL1ChainType(cliCtx.String("l1-chain-type"))
	if err != nil {
		return nil, fmt.Errorf("invalid --l1-chain-type: %w", err)
	}

	cfg := &Config{
		L1ChainID:   cliCtx.Int("l1-chain-id"),
		L2ChainID:   cliCtx.Int("l2-chain-id"),
		L1ChainType: l1ChainType,
		RPCURL:      rpcURL,
		PrivateKey:  privateKey,
		EOAAddress:  eoaAddress,

		// Role addresses default to EOA
		SuperchainProxyAdminOwner: getOrDefault(cliCtx.String("superchain-proxy-admin-owner"), eoaAddress),
		ProtocolVersionsOwner:     getOrDefault(cliCtx.String("protocol-versions-owner"), eoaAddress),
		Guardian:                  getOrDefault(cliCtx.String("guardian"), eoaAddress),
		UpgradeController:         getOrDefault(cliCtx.String("upgrade-controller"), eoaAddress),
		Challenger:                getOrDefault(cliCtx.String("challenger"), eoaAddress),

		WorkspaceFolder: workspaceFolder,
		WorkDir:         workDir,

		// Funding options
		FunderPrivateKey: strings.TrimPrefix(cliCtx.String("funder-private-key"), "0x"),
		FundAmount:       cliCtx.String("fund-amount"),
		MinBalance:       cliCtx.String("min-balance"),

		DeployCREATE2:    cliCtx.Bool("deploy-create2"),
		SkipBuild:        cliCtx.Bool("skip-build"),
		Verbose:          cliCtx.Bool("verbose"),
		ForceRedeploy:    cliCtx.Bool("force-redeploy"),
		ArtifactsLocator: cliCtx.String("artifacts-locator"),
		Resume:           cliCtx.Bool("resume"),
	}

	// If --resume is set and --workdir is not explicitly provided, find the most recent workdir
	if cfg.Resume && cliCtx.String("workdir") == "" {
		recentWorkdir, err := findMostRecentWorkdir(cfg.WorkspaceFolder, cfg.L1ChainID, cfg.L2ChainID)
		if err != nil {
			return nil, fmt.Errorf("--resume failed: %w", err)
		}
		cfg.WorkDir = recentWorkdir
	}

	return cfg, nil
}

// OpDeployerBin returns the path to the op-deployer binary
func (c *Config) OpDeployerBin() string {
	return filepath.Join(c.WorkspaceFolder, "optimism", "op-deployer", "bin", "op-deployer")
}

// OpGethBin returns the path to the op-geth binary
func (c *Config) OpGethBin() string {
	return filepath.Join(c.WorkspaceFolder, "op-geth", "build", "bin", "geth")
}

// LogPath returns the path to a log file
func (c *Config) LogPath(filename string) string {
	return filepath.Join(c.WorkDir, "logs", filename)
}

// MasterLogPath returns the path to the master log file
func (c *Config) MasterLogPath() string {
	return c.LogPath("setup.log")
}

// DeployerOutputPath returns the path to a deployer output file
func (c *Config) DeployerOutputPath(filename string) string {
	return filepath.Join(c.WorkDir, ".deployer", filename)
}

// CacheDir returns the path to the cache directory for artifacts
func (c *Config) CacheDir() string {
	return filepath.Join(c.WorkspaceFolder, "cache")
}

// IntentFilePath returns the path to intent.toml
func (c *Config) IntentFilePath() string {
	return filepath.Join(c.WorkDir, "intent.toml")
}

// StateFilePath returns the path to state.json
func (c *Config) StateFilePath() string {
	return filepath.Join(c.WorkDir, "state.json")
}

// SuperchainOutputPath returns the path to superchain bootstrap output
func (c *Config) SuperchainOutputPath() string {
	return c.DeployerOutputPath("superchain_testnet-sync_broadcast.json")
}

// PrivateKeyWith0x returns the private key with 0x prefix
func (c *Config) PrivateKeyWith0x() string {
	if strings.HasPrefix(c.PrivateKey, "0x") {
		return c.PrivateKey
	}
	return "0x" + c.PrivateKey
}

// FunderPrivateKeyWith0x returns the funder private key with 0x prefix
func (c *Config) FunderPrivateKeyWith0x() string {
	if c.FunderPrivateKey == "" {
		return ""
	}
	if strings.HasPrefix(c.FunderPrivateKey, "0x") {
		return c.FunderPrivateKey
	}
	return "0x" + c.FunderPrivateKey
}

// HasFunder returns true if a funder private key is configured
func (c *Config) HasFunder() bool {
	return c.FunderPrivateKey != ""
}

// L2ChainIDHexPadded returns L2 chain ID as hex padded to 64 characters (32 bytes)
func (c *Config) L2ChainIDHexPadded() string {
	return fmt.Sprintf("0x%064x", c.L2ChainID)
}

// InitMasterLog initializes the master log file
func (c *Config) InitMasterLog() error {
	f, err := os.Create(c.MasterLogPath())
	if err != nil {
		return fmt.Errorf("failed to create master log: %w", err)
	}
	c.masterLogFile = f

	// Write header
	c.LogToMaster("=== Setup started at %s ===", time.Now().Format(time.RFC3339))
	c.LogToMaster("L1_CHAIN_ID: %d", c.L1ChainID)
	c.LogToMaster("L1_CHAIN_TYPE: %s", c.L1ChainType)
	c.LogToMaster("L2_CHAIN_ID: %d", c.L2ChainID)
	c.LogToMaster("RPC_URL: %s", c.RPCURL)
	c.LogToMaster("EOA_ADDRESS: %s", c.EOAAddress)
	c.LogToMaster("ARTIFACTS_LOCATOR: %s", c.ArtifactsLocator)
	c.LogToMaster("")

	return nil
}

// LogToMaster writes to the master log file
func (c *Config) LogToMaster(format string, args ...interface{}) {
	if c.masterLogFile != nil {
		msg := fmt.Sprintf(format, args...)
		fmt.Fprintln(c.masterLogFile, msg)
	}
}

// Close closes any open resources
func (c *Config) Close() {
	if c.masterLogFile != nil {
		c.masterLogFile.Close()
	}
}

// getOrDefault returns the value if non-empty, otherwise the default
func getOrDefault(value, defaultValue string) string {
	if value == "" {
		return defaultValue
	}
	return value
}

// findWorkspaceRoot finds the rollup workspace root by looking for go.mod with the rollup module
func findWorkspaceRoot() (string, error) {
	// Try multiple starting points
	startDirs := []string{}

	// 1. Current working directory
	if cwd, err := os.Getwd(); err == nil {
		startDirs = append(startDirs, cwd)
	}

	// 2. Executable path (useful when running from debugger)
	if execPath, err := os.Executable(); err == nil {
		startDirs = append(startDirs, filepath.Dir(execPath))
	}

	// Try each starting point
	for _, startDir := range startDirs {
		if root := walkUpToFindRoot(startDir); root != "" {
			return root, nil
		}
	}

	// Fallback to current working directory
	return os.Getwd()
}

// walkUpToFindRoot walks up the directory tree to find the workspace root
func walkUpToFindRoot(startDir string) string {
	dir := startDir

	for {
		// Check for go.mod with rollup module
		goModPath := filepath.Join(dir, "go.mod")
		if _, err := os.Stat(goModPath); err == nil {
			content, err := os.ReadFile(goModPath)
			if err == nil && strings.Contains(string(content), "github.com/jurajpiar/rollup") {
				return dir
			}
		}

		// Check for optimism/op-deployer directory structure
		deployerPath := filepath.Join(dir, "optimism", "op-deployer")
		if info, err := os.Stat(deployerPath); err == nil && info.IsDir() {
			return dir
		}

		// Go up one level
		parent := filepath.Dir(dir)
		if parent == dir {
			// Reached filesystem root
			return ""
		}
		dir = parent
	}
}

// findMostRecentWorkdir finds the most recent work directory for the given chain IDs
func findMostRecentWorkdir(workspaceFolder string, l1ChainID, l2ChainID int) (string, error) {
	entries, err := os.ReadDir(workspaceFolder)
	if err != nil {
		return "", fmt.Errorf("failed to read workspace folder: %w", err)
	}

	// Pattern: {l1chainid}_{date}_{l2chainid}
	// Example: 33_27_01_2026_110002
	prefix := fmt.Sprintf("%d_", l1ChainID)
	suffix := fmt.Sprintf("_%d", l2ChainID)

	var candidates []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		// Check if directory matches our pattern
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) {
			// Check if it has an intent.toml (valid deployment directory)
			intentPath := filepath.Join(workspaceFolder, name, "intent.toml")
			if _, err := os.Stat(intentPath); err == nil {
				candidates = append(candidates, name)
			}
		}
	}

	if len(candidates) == 0 {
		return "", fmt.Errorf("no existing work directories found for L1=%d, L2=%d", l1ChainID, l2ChainID)
	}

	// Sort by modification time (most recent first)
	type dirInfo struct {
		name    string
		modTime time.Time
	}
	var dirs []dirInfo
	for _, name := range candidates {
		path := filepath.Join(workspaceFolder, name)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		dirs = append(dirs, dirInfo{name: name, modTime: info.ModTime()})
	}

	// Sort by mod time descending
	for i := 0; i < len(dirs)-1; i++ {
		for j := i + 1; j < len(dirs); j++ {
			if dirs[j].modTime.After(dirs[i].modTime) {
				dirs[i], dirs[j] = dirs[j], dirs[i]
			}
		}
	}

	if len(dirs) == 0 {
		return "", fmt.Errorf("no valid work directories found for L1=%d, L2=%d", l1ChainID, l2ChainID)
	}

	mostRecent := filepath.Join(workspaceFolder, dirs[0].name)
	return mostRecent, nil
}
