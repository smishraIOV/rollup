package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/urfave/cli/v2"
)

func main() {
	app := &cli.App{
		Name:  "run-setup",
		Usage: "Deploy OP Stack rollup contracts and generate configuration files",
		Flags: []cli.Flag{
			&cli.IntFlag{
				Name:     "l1-chain-id",
				Usage:    "L1 chain ID",
				Required: true,
				EnvVars:  []string{"L1_CHAIN_ID"},
			},
			&cli.IntFlag{
				Name:     "l2-chain-id",
				Usage:    "L2 chain ID",
				Required: true,
				EnvVars:  []string{"L2_CHAIN_ID"},
			},
			&cli.StringFlag{
				Name:    "l1-chain-type",
				Usage:   "L1 chain type: 'ethereum' or 'rsk' (RSK uses legacy transactions)",
				Value:   "rsk",
				EnvVars: []string{"L1_CHAIN_TYPE"},
			},
			&cli.StringFlag{
				Name:     "rpc-url",
				Usage:    "L1 RPC URL (must start with http:// or https://)",
				Required: true,
				EnvVars:  []string{"RPC_URL"},
			},
			&cli.StringFlag{
				Name:     "private-key",
				Usage:    "Private key for deployment (with or without 0x prefix)",
				Required: true,
				EnvVars:  []string{"PRIVATE_KEY"},
			},
			&cli.StringFlag{
				Name:     "eoa-address",
				Usage:    "EOA address for ownership roles",
				Required: true,
				EnvVars:  []string{"EOA_ADDRESS"},
			},
			&cli.BoolFlag{
				Name:    "deploy-create2",
				Usage:   "Deploy CREATE2 factory if not present (for regtest/private networks)",
				Value:   false,
				EnvVars: []string{"DEPLOY_CREATE2"},
			},
			&cli.StringFlag{
				Name:    "funder-private-key",
				Usage:   "Private key of a pre-funded account to fund EOA (e.g., RSK cow account)",
				EnvVars: []string{"FUNDER_PRIVATE_KEY"},
			},
			&cli.StringFlag{
				Name:    "fund-amount",
				Usage:   "Amount to fund EOA with (e.g., '10ether', '1000000000000000000')",
				Value:   "10ether",
				EnvVars: []string{"FUND_AMOUNT"},
			},
			&cli.StringFlag{
				Name:    "min-balance",
				Usage:   "Minimum balance EOA should have before skipping funding (e.g., '1ether')",
				Value:   "1ether",
				EnvVars: []string{"MIN_BALANCE"},
			},
			&cli.StringFlag{
				Name:    "superchain-proxy-admin-owner",
				Usage:   "Superchain proxy admin owner address (defaults to EOA_ADDRESS)",
				EnvVars: []string{"SUPERCHAIN_PROXY_ADMIN_OWNER"},
			},
			&cli.StringFlag{
				Name:    "protocol-versions-owner",
				Usage:   "Protocol versions owner address (defaults to EOA_ADDRESS)",
				EnvVars: []string{"PROTOCOL_VERSIONS_OWNER"},
			},
			&cli.StringFlag{
				Name:    "guardian",
				Usage:   "Guardian address (defaults to EOA_ADDRESS)",
				EnvVars: []string{"GUARDIAN"},
			},
			&cli.StringFlag{
				Name:    "upgrade-controller",
				Usage:   "Upgrade controller address (defaults to EOA_ADDRESS)",
				EnvVars: []string{"UPGRADE_CONTROLLER"},
			},
			&cli.StringFlag{
				Name:    "challenger",
				Usage:   "Challenger address (defaults to EOA_ADDRESS)",
				EnvVars: []string{"CHALLENGER"},
			},
			&cli.StringFlag{
				Name:    "workdir",
				Usage:   "Working directory (defaults to auto-generated based on chain IDs and date)",
				EnvVars: []string{"WORKDIR"},
			},
			&cli.BoolFlag{
				Name:    "skip-build",
				Usage:   "Skip building op-deployer (use existing binary)",
				Value:   false,
				EnvVars: []string{"SKIP_BUILD"},
			},
			&cli.BoolFlag{
				Name:    "verbose",
				Aliases: []string{"v"},
				Usage:   "Enable verbose output",
				Value:   false,
				EnvVars: []string{"VERBOSE"},
			},
		&cli.BoolFlag{
			Name:    "force-redeploy",
			Usage:   "Force redeployment even if contracts already exist on-chain",
			Value:   false,
			EnvVars: []string{"FORCE_REDEPLOY"},
		},
		&cli.StringFlag{
			Name:    "artifacts-locator",
			Usage:   "Artifacts locator: 'embedded', 'file:///path/to/artifacts', or 'https://...' URL",
			Value:   "embedded",
			EnvVars: []string{"ARTIFACTS_LOCATOR"},
		},
		&cli.BoolFlag{
			Name:    "resume",
			Usage:   "Resume from most recent work directory instead of creating a new one",
			Value:   false,
			EnvVars: []string{"RESUME"},
		},
	},
		Action: runSetup,
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func runSetup(cliCtx *cli.Context) error {
	// Create context with cancellation
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Setup signal handling
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigChan
		printError("Received signal %v, shutting down...", sig)
		cancel()
	}()

	// Build configuration from CLI flags
	cfg, err := NewConfigFromCLI(cliCtx)
	if err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}

	// Create runner
	runner := NewRunner(cfg)

	// Run the setup
	return runner.Run(ctx)
}

// Runner orchestrates the setup process
type Runner struct {
	cfg       *Config
	startTime time.Time
}

// NewRunner creates a new setup runner
func NewRunner(cfg *Config) *Runner {
	return &Runner{
		cfg: cfg,
	}
}

// Run executes the full setup process
func (r *Runner) Run(ctx context.Context) error {
	r.startTime = time.Now()

	printStatus("═══════════════════════════════════════════════════════════")
	printStatus("OP Stack Rollup Setup (Direct Mode)")
	printStatus("═══════════════════════════════════════════════════════════")
	printStatus("L1 Chain ID: %d", r.cfg.L1ChainID)
	printStatus("L1 Chain Type: %s", r.cfg.L1ChainType)
	printStatus("L2 Chain ID: %d", r.cfg.L2ChainID)
	printStatus("RPC URL: %s", r.cfg.RPCURL)
	printStatus("EOA Address: %s", r.cfg.EOAAddress)
	printStatus("Deploy CREATE2: %v", r.cfg.DeployCREATE2)
	printStatus("Force Redeploy: %v", r.cfg.ForceRedeploy)
	printStatus("Resume Mode: %v", r.cfg.Resume)
	printStatus("Artifacts Locator: %s", r.cfg.ArtifactsLocator)
	if r.cfg.HasFunder() {
		printStatus("Funder configured: yes (will fund EOA with %s if below %s)", r.cfg.FundAmount, r.cfg.MinBalance)
	}
	printStatus("Work Directory: %s", r.cfg.WorkDir)
	printStatus("═══════════════════════════════════════════════════════════")

	// Initialize work directory
	if err := r.initWorkDir(); err != nil {
		return fmt.Errorf("failed to initialize work directory: %w", err)
	}

	// Initialize master log
	if err := r.cfg.InitMasterLog(); err != nil {
		return fmt.Errorf("failed to initialize master log: %w", err)
	}

	// Check required tools (only cast needed for CREATE2/funding)
	printStep("Checking required tools...")
	if err := checkRequiredTools(r.cfg.Verbose); err != nil {
		return fmt.Errorf("tool check failed: %w", err)
	}

	// Fund EOA if funder is configured
	if r.cfg.HasFunder() {
		printStep("Checking/funding EOA account...")
		if err := fundEOAIfNeeded(ctx, r.cfg); err != nil {
			return fmt.Errorf("failed to fund EOA: %w", err)
		}
	}

	// Deploy CREATE2 factory if needed
	if r.cfg.DeployCREATE2 {
		printStep("Checking/deploying CREATE2 factory...")
		if err := deployCREATE2IfNeeded(ctx, r.cfg); err != nil {
			return fmt.Errorf("failed to deploy CREATE2 factory: %w", err)
		}
	}

	// Create deployer service for direct function calls
	logger := createLogger()
	deployer := NewDeployerService(r.cfg, logger)

	// Run deployment steps directly (allows debugging into op-deployer code)
	steps := r.buildDirectSteps(deployer)

	for i, step := range steps {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		printProgress(i+1, len(steps))
		printStep("Running: %s", step.name)

		startTime := time.Now()
		if err := step.fn(ctx); err != nil {
			return fmt.Errorf("step '%s' failed: %w", step.name, err)
		}

		elapsed := time.Since(startTime)
		printStatus("✓ %s completed successfully (%.1fs)", step.name, elapsed.Seconds())
	}

	// Print summary
	r.printSummary(len(steps))

	return nil
}

func (r *Runner) initWorkDir() error {
	// Create directories
	dirs := []string{
		r.cfg.WorkDir,
		filepath.Join(r.cfg.WorkDir, ".deployer"),
		filepath.Join(r.cfg.WorkDir, "logs"),
		r.cfg.CacheDir(), // Cache directory for artifacts
	}

	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	printStatus("Created work directory: %s", r.cfg.WorkDir)
	return nil
}

// directStep represents a step that calls op-deployer functions directly
type directStep struct {
	name string
	fn   func(ctx context.Context) error
}

func (r *Runner) buildDirectSteps(d *DeployerService) []directStep {
	return []directStep{
		{
			name: "OP-Deployer Initialise",
			fn: func(ctx context.Context) error {
				if err := d.Init(ctx); err != nil {
					return err
				}
				// Update config files after init
				return updateConfigFiles(r.cfg)
			},
		},
		{
			name: "OP-Deployer Bootstrap Superchain",
			fn: func(ctx context.Context) error {
				_, err := d.BootstrapSuperchain(ctx)
				return err
			},
		},
		{
			name: "OP-Deployer Apply",
			fn:   d.Apply,
		},
		{
			name: "OP-Deployer Inspect Genesis",
			fn: func(ctx context.Context) error {
				return d.InspectGenesis(ctx, filepath.Join(r.cfg.WorkDir, "genesis.json"))
			},
		},
		{
			name: "OP-Deployer Inspect Rollup",
			fn: func(ctx context.Context) error {
				return d.InspectRollup(ctx, filepath.Join(r.cfg.WorkDir, "rollup.json"))
			},
		},
		{
			name: "OP-Deployer Inspect L1",
			fn: func(ctx context.Context) error {
				return d.InspectL1(ctx, filepath.Join(r.cfg.WorkDir, "l1.json"))
			},
		},
		{
			name: "OP-Deployer Inspect Deploy Config",
			fn: func(ctx context.Context) error {
				return d.InspectDeployConfig(ctx, filepath.Join(r.cfg.WorkDir, "deploy-config.json"))
			},
		},
		{
			name: "OP-Deployer Inspect L2 Semvers",
			fn: func(ctx context.Context) error {
				return d.InspectL2Semvers(ctx, filepath.Join(r.cfg.WorkDir, "l2-semvers.json"))
			},
		},
	}
}

func (r *Runner) printSummary(totalSteps int) {
	elapsed := time.Since(r.startTime)
	minutes := int(elapsed.Minutes())
	seconds := int(elapsed.Seconds()) % 60

	fmt.Println()
	printStatus("═══════════════════════════════════════════════════════════")
	printStatus("All %d steps completed successfully!", totalSteps)
	printStatus("Total time: %dm %ds", minutes, seconds)
	printStatus("Work directory: %s", r.cfg.WorkDir)
	printStatus("Master log: %s", r.cfg.MasterLogPath())
	printStatus("═══════════════════════════════════════════════════════════")

	// Write completion to master log
	r.cfg.LogToMaster("")
	r.cfg.LogToMaster("=== Setup completed successfully at %s ===", time.Now().Format(time.RFC3339))
	r.cfg.LogToMaster("Total time: %dm %ds", minutes, seconds)
}
