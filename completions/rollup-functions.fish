# Wrapper functions for rollup toolchain (go run)
# Sourced at shell startup via conf.d — enables completions without compiled binaries.
#
# Install: ln -sf /path/to/rollup/completions/rollup-functions.fish ~/.config/fish/conf.d/
#
# Override the repo path:  set -U ROLLUP_SRC /your/path/to/rollup

set -q ROLLUP_SRC; or set -g ROLLUP_SRC (realpath (status dirname)/../src/jurajpiar/rollup 2>/dev/null; or echo $HOME/src/jurajpiar/rollup)

function rollup-experiment -w rollup-experiment -d 'Run rollup-experiment via go run'
    go run $ROLLUP_SRC/cmd/rollup-experiment/ $argv
end

function rollup-monitor -w rollup-monitor -d 'Run rollup-monitor via go run'
    go run $ROLLUP_SRC/cmd/rollup-monitor/ $argv
end

function rollup-node -w rollup-node -d 'Run rollup-node via go run'
    go run $ROLLUP_SRC/cmd/rollup-node/ $argv
end

function rollup-healthcheck -w rollup-healthcheck -d 'Run rollup-healthcheck via go run'
    go run $ROLLUP_SRC/cmd/rollup-healthcheck/ $argv
end

function deploy-rollup -w deploy-rollup -d 'Run deploy-rollup via go run'
    go run $ROLLUP_SRC/cmd/deploy-rollup/ $argv
end
