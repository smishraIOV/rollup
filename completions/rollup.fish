# Fish completions for rollup toolchain
# Install:
#   ln -sf (pwd)/completions/rollup.fish ~/.config/fish/completions/
#   ln -sf (pwd)/completions/rollup-functions.fish ~/.config/fish/conf.d/

# ==============================================================================
# rollup-experiment
# ==============================================================================

complete -c rollup-experiment -f

complete -c rollup-experiment -l config -s c -r -F \
    -d 'Path to experiment TOML config file'
complete -c rollup-experiment -l output -s o -r -F \
    -d 'Output directory for CSV and reports'
complete -c rollup-experiment -l batcher-bin -r -F \
    -d 'Path to compiled batcher binary'
complete -c rollup-experiment -l no-batcher \
    -d 'Skip batcher management (assume batcher is already running)'
complete -c rollup-experiment -l log-level -r \
    -a 'debug info warn error' \
    -d 'Log level'
complete -c rollup-experiment -l help -s h \
    -d 'Show help'

# ==============================================================================
# rollup-monitor
# ==============================================================================

complete -c rollup-monitor -f

complete -c rollup-monitor -l config -s c -r -F \
    -d 'Path to TOML config file'
complete -c rollup-monitor -l l1-rpc -r \
    -d 'L1 (RSK) RPC URL (overrides config)'
complete -c rollup-monitor -l l2-rpc -r \
    -d 'L2 execution RPC URL (overrides config)'
complete -c rollup-monitor -l node-rpc -r \
    -d 'op-node RPC URL for sync status (overrides config)'
complete -c rollup-monitor -l workdir -r -F \
    -d 'Working directory containing rollup.json and l1.json'
complete -c rollup-monitor -l private-key -r \
    -d 'Private key (hex) for sending txs'
complete -c rollup-monitor -l history-blocks -r \
    -d 'Number of L2 blocks to replay from chain on startup (0 = disabled)'
complete -c rollup-monitor -l load-stats -r -F \
    -d 'Path to CSV stats file to load on startup'
complete -c rollup-monitor -l headless \
    -d 'Run without TUI (log-only mode, for use in scripts/CI)'
complete -c rollup-monitor -l help -s h \
    -d 'Show help'

# ==============================================================================
# rollup-node
# ==============================================================================

complete -c rollup-node -f

# Core flags
complete -c rollup-node -l l1-rpc -r \
    -d 'L1 RPC endpoint URL'
complete -c rollup-node -l l1-beacon -r \
    -d 'L1 Beacon API endpoint URL'
complete -c rollup-node -l rollup-config -r -F \
    -d 'Path to rollup config JSON file'
complete -c rollup-node -l genesis -r -F \
    -d 'Path to genesis JSON file'
complete -c rollup-node -l datadir -r -F \
    -d 'Data directory for op-geth'
complete -c rollup-node -l jwt-secret -r -F \
    -d 'Path to JWT secret file (created if missing)'
complete -c rollup-node -l config -r -F \
    -d 'Path to TOML config file for subsystem overrides'

# L2 RPC flags
complete -c rollup-node -l l2-http-addr -r \
    -d 'L2 HTTP RPC address'
complete -c rollup-node -l l2-http-port -r \
    -d 'L2 HTTP RPC port'
complete -c rollup-node -l l2-ws-addr -r \
    -d 'L2 WebSocket RPC address'
complete -c rollup-node -l l2-ws-port -r \
    -d 'L2 WebSocket RPC port'
complete -c rollup-node -l l2-auth-addr -r \
    -d 'L2 Engine API (auth) address'
complete -c rollup-node -l l2-auth-port -r \
    -d 'L2 Engine API (auth) port'

# op-node RPC
complete -c rollup-node -l op-node-rpc-addr -r \
    -d 'op-node RPC address'
complete -c rollup-node -l op-node-rpc-port -r \
    -d 'op-node RPC port'

# Sequencer
complete -c rollup-node -l sequencer \
    -d 'Enable sequencer mode'
complete -c rollup-node -l l1-chain-config -r -F \
    -d 'Path to L1 chain config JSON file'

# Batcher
complete -c rollup-node -l with-batcher \
    -d 'Enable batcher in the same process'
complete -c rollup-node -l batcher-private-key -r \
    -d 'Private key for batcher batch transactions'
complete -c rollup-node -l batcher-poll-interval -r \
    -d 'How often the batcher polls L2 for new blocks (e.g. 6s)'
complete -c rollup-node -l batcher-max-channel-duration -r \
    -d 'Maximum L1 blocks to keep a channel open (0 = disabled)'

# Proposer
complete -c rollup-node -l with-proposer \
    -d 'Enable proposer in the same process'
complete -c rollup-node -l proposer-private-key -r \
    -d 'Private key for proposer proposals'
complete -c rollup-node -l dispute-game-factory-address -r \
    -d 'DisputeGameFactory contract address on L1'
complete -c rollup-node -l proposer-proposal-interval -r \
    -d 'Delay between submitting L2 output proposals (e.g. 12s)'
complete -c rollup-node -l proposer-game-type -r \
    -d 'Dispute game type (1 = permissioned)'

# Consensus monitor
complete -c rollup-node -l consensus-monitor-window -r \
    -d 'Time window for counting consensus errors before restart'
complete -c rollup-node -l consensus-monitor-threshold -r \
    -d 'Error count within window to trigger restart'
complete -c rollup-node -l consensus-max-restarts -r \
    -d 'Max consensus restarts within restart window'
complete -c rollup-node -l consensus-restart-window -r \
    -d 'Time window for counting restarts (circuit breaker)'
complete -c rollup-node -l consensus-restart-cooldown -r \
    -d 'Delay between stopping and restarting consensus'

complete -c rollup-node -l help -s h \
    -d 'Show help'

# ==============================================================================
# rollup-healthcheck
# ==============================================================================

complete -c rollup-healthcheck -f

complete -c rollup-healthcheck -l config -s c -r -F \
    -d 'Path to TOML config file (experiment.toml or rollup-monitor.toml format)'
complete -c rollup-healthcheck -l l1-rpc -r \
    -d 'L1 RPC endpoint URL'
complete -c rollup-healthcheck -l l2-rpc -r \
    -d 'L2 execution engine RPC URL'
complete -c rollup-healthcheck -l node-rpc -r \
    -d 'op-node consensus RPC URL'
complete -c rollup-healthcheck -l private-key -r \
    -d 'Private key (hex) for funding checks and tx test'
complete -c rollup-healthcheck -l workdir -r -F \
    -d 'Deployment working directory containing rollup.json and l1.json'
complete -c rollup-healthcheck -l watch \
    -d 'Run checks continuously on an interval'
complete -c rollup-healthcheck -l interval -r \
    -d 'Polling interval for watch mode (Go duration syntax, e.g. 30s)'
complete -c rollup-healthcheck -l log-level -r \
    -a 'debug info warn error' \
    -d 'Log level'
complete -c rollup-healthcheck -l help -s h \
    -d 'Show help'

# ==============================================================================
# deploy-rollup
# ==============================================================================

complete -c deploy-rollup -f

# Required flags
complete -c deploy-rollup -l l1-chain-id -r \
    -d 'L1 chain ID'
complete -c deploy-rollup -l l2-chain-id -r \
    -d 'L2 chain ID'
complete -c deploy-rollup -l rpc-url -r \
    -d 'L1 RPC URL (must start with http:// or https://)'
complete -c deploy-rollup -l private-key -r \
    -d 'Private key for deployment (with or without 0x prefix)'
complete -c deploy-rollup -l eoa-address -r \
    -d 'EOA address for ownership roles'

# Funding / CREATE2
complete -c deploy-rollup -l deploy-create2 \
    -d 'Deploy CREATE2 factory if not present (regtest/private networks)'
complete -c deploy-rollup -l funder-private-key -r \
    -d 'Private key of a pre-funded account to fund EOA (e.g. RSK cow account)'
complete -c deploy-rollup -l fund-amount -r \
    -d 'Amount to fund EOA with (e.g. 10ether, 1000000000000000000)'
complete -c deploy-rollup -l min-balance -r \
    -d 'Minimum balance EOA should have before skipping funding (e.g. 1ether)'

# Role overrides
complete -c deploy-rollup -l superchain-proxy-admin-owner -r \
    -d 'Superchain proxy admin owner address (defaults to EOA)'
complete -c deploy-rollup -l protocol-versions-owner -r \
    -d 'Protocol versions owner address (defaults to EOA)'
complete -c deploy-rollup -l guardian -r \
    -d 'Guardian address (defaults to EOA)'
complete -c deploy-rollup -l upgrade-controller -r \
    -d 'Upgrade controller address (defaults to EOA)'
complete -c deploy-rollup -l challenger -r \
    -d 'Challenger address (defaults to EOA)'
complete -c deploy-rollup -l proposer -r \
    -d 'Proposer address (defaults to EOA)'
complete -c deploy-rollup -l batcher -r \
    -d 'Batcher address (defaults to EOA)'

# Deployment options
complete -c deploy-rollup -l workdir -r -F \
    -d 'Working directory (defaults to auto-generated)'
complete -c deploy-rollup -l l1-block-time -r \
    -d 'L1 block time in seconds (default: 12 Ethereum, 30 RSK)'
complete -c deploy-rollup -l verbose -s v \
    -d 'Enable verbose output'
complete -c deploy-rollup -l force-redeploy \
    -d 'Force redeployment even if contracts already exist'
complete -c deploy-rollup -l foundry-profile -r \
    -d 'Foundry profile for contract compilation (auto-detects rsk for chain 31)'
complete -c deploy-rollup -l use-split-deploy \
    -d 'Use split deployment for RSK gas limit compatibility'
complete -c deploy-rollup -l skip-fault-proofs \
    -d 'Skip large fault proof contracts for RSK compatibility'

# Dispute game / withdrawal delays
complete -c deploy-rollup -l deploy-dispute-game \
    -d 'Deploy PermissionedDisputeGameStub to an existing chain'
complete -c deploy-rollup -l proof-maturity-delay -r \
    -d 'Proof maturity delay in seconds before withdrawal finalization'
complete -c deploy-rollup -l dispute-game-finality-delay -r \
    -d 'Dispute game finality delay in seconds'
complete -c deploy-rollup -l withdrawal-delay -r \
    -d 'Withdrawal delay in seconds for DelayedWETH'

complete -c deploy-rollup -l help -s h \
    -d 'Show help'
