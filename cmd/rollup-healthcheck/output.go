package main

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
)

// ANSI color codes for terminal output.
const (
	colorReset  = "\033[0m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorRed    = "\033[31m"
	colorGray   = "\033[90m"
)

// statusColor returns the ANSI color code for a check status.
func statusColor(s CheckStatus) string {
	switch s {
	case StatusPass:
		return colorGreen
	case StatusWarn:
		return colorYellow
	case StatusFail:
		return colorRed
	case StatusSkip:
		return colorGray
	}
	return colorReset
}

// separatorLine is the moving boundary drawn below the last updated result.
const separatorLine = "────────────────────────────────────────────────────────────"

// printResult prints a single check result with aligned dot leaders.
//
// When overwrite is true the function uses ANSI codes to overwrite the current
// terminal line (which holds either the separator from the previous call or a
// stale result on the very first call) and then draws the separator on the
// next line without advancing the cursor past it. This makes the separator
// appear to move down one position with each new result.
func printResult(out io.Writer, r CheckResult, overwrite bool) {
	tag := fmt.Sprintf("[%s]", r.Status)
	color := statusColor(r.Status)

	// Fixed-width name column with dot leaders
	const nameWidth = 32
	name := r.Name
	if len(name) > nameWidth {
		name = name[:nameWidth]
	}
	dots := nameWidth - len(name)
	if dots < 2 {
		dots = 2
	}

	if overwrite {
		// \r\033[2K  – move to col 0 and erase the current line (separator or stale result)
		// print result + \n  – cursor advances to next line
		// \033[2K…  – erase that next line and draw the new separator (no \n so cursor stays there)
		fmt.Fprintf(out, "\r\033[2K%s%-6s%s %s %s %s\n\033[2K%s%s%s",
			color, tag, colorReset,
			name, strings.Repeat(".", dots), r.Message,
			colorGray, separatorLine, colorReset,
		)
	} else {
		fmt.Fprintf(out, "%s%-6s%s %s %s %s\n",
			color, tag, colorReset,
			name,
			strings.Repeat(".", dots),
			r.Message,
		)
	}
}

// printSummary prints a summary line with counts.
//
// When overwrite is true the cursor is sitting on the separator line that was
// left by the last printResult call (at the blank-line slot before the
// summary). The separator is cleared to form the blank line, then the stale
// summary text on the following line is cleared before the new summary is
// written.
func printSummary(out io.Writer, results []CheckResult, overwrite bool) {
	var pass, warn, fail, skip int
	for _, r := range results {
		switch r.Status {
		case StatusPass:
			pass++
		case StatusWarn:
			warn++
		case StatusFail:
			fail++
		case StatusSkip:
			skip++
		}
	}

	parts := []string{}
	if pass > 0 {
		parts = append(parts, fmt.Sprintf("%s%d passed%s", colorGreen, pass, colorReset))
	}
	if warn > 0 {
		parts = append(parts, fmt.Sprintf("%s%d warning%s", colorYellow, warn, colorReset))
	}
	if fail > 0 {
		parts = append(parts, fmt.Sprintf("%s%d failed%s", colorRed, fail, colorReset))
	}
	if skip > 0 {
		parts = append(parts, fmt.Sprintf("%s%d skipped%s", colorGray, skip, colorReset))
	}

	if overwrite {
		// \r\033[2K  – clear separator → becomes the blank line before summary
		// \n         – advance to the summary line
		// \r\033[2K  – clear stale summary text
		fmt.Fprintf(out, "\r\033[2K\n\r\033[2K%s\n", strings.Join(parts, ", "))
	} else {
		fmt.Fprintln(out)
		fmt.Fprintln(out, strings.Join(parts, ", "))
	}
}

// sendNotification sends a system notification for failed checks.
// On macOS it uses osascript; on Linux it tries notify-send.
func sendNotification(failures []CheckResult) {
	if len(failures) == 0 {
		return
	}

	title := fmt.Sprintf("rollup-healthcheck: %d failed", len(failures))

	var names []string
	for _, f := range failures {
		names = append(names, f.Name)
	}
	body := strings.Join(names, ", ")

	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf(`display notification %q with title %q sound name "Basso"`, body, title)
		exec.Command("osascript", "-e", script).Run() //nolint:errcheck
	case "linux":
		exec.Command("notify-send", "--urgency=critical", title, body).Run() //nolint:errcheck
	}
}

// runOnce runs all health checks in dependency order and prints results to out.
// When overwrite is true results are written using in-place ANSI overwrite with
// a moving separator (see printResult). Returns exit code (0 = pass, 1 = fail),
// the full list of results, and the number of terminal lines written.
func runOnce(ctx context.Context, cfg *HealthConfig, out io.Writer, overwrite bool) (int, []CheckResult, int) {
	var results []CheckResult
	linesWritten := 0

	pr := func(r CheckResult) {
		printResult(out, r, overwrite)
		linesWritten++
	}

	// Phase 1: RPC connectivity (prerequisites for all other checks)
	l2Result, l2rpc := checkL2RPC(ctx, cfg)
	results = append(results, l2Result)

	l1Result, l1rpc := checkL1RPC(ctx, cfg)
	results = append(results, l1Result)

	nodeResult := checkNodeRPC(ctx, cfg)
	results = append(results, nodeResult)

	// Print RPC results immediately so the user sees progress
	for _, r := range results {
		pr(r)
	}

	// Phase 2: Block production checks (run in parallel)
	// These are the slowest checks so we run them concurrently.
	type blockCheckResult struct {
		result CheckResult
		isL2   bool
	}
	blockCh := make(chan blockCheckResult, 2)

	go func() {
		r := checkL2BlockProduction(ctx, cfg, l2rpc)
		blockCh <- blockCheckResult{result: r, isL2: true}
	}()
	go func() {
		r := checkL1BlockProduction(ctx, cfg, l1rpc)
		blockCh <- blockCheckResult{result: r, isL2: false}
	}()

	var l2BlocksOK bool
	var blockResults []CheckResult
	for i := 0; i < 2; i++ {
		br := <-blockCh
		blockResults = append(blockResults, br.result)
		if br.isL2 && br.result.Status == StatusPass {
			l2BlocksOK = true
		}
	}

	// Print block production results in a stable order (L2 first, L1 second)
	for _, br := range blockResults {
		if strings.HasPrefix(br.Name, "L2") {
			pr(br)
		}
	}
	for _, br := range blockResults {
		if strings.HasPrefix(br.Name, "L1") {
			pr(br)
		}
	}
	results = append(results, blockResults...)

	// Phase 3: Sync status
	syncResult := checkSyncStatus(ctx, cfg)
	pr(syncResult)
	results = append(results, syncResult)

	// Phase 4: Batcher health
	batcherResult := checkBatcherHealth(ctx, cfg, l1rpc)
	pr(batcherResult)
	results = append(results, batcherResult)

	// Phase 5: Account funding
	fundingResults := checkFunding(ctx, cfg, l1rpc, l2rpc)
	for _, r := range fundingResults {
		pr(r)
	}
	results = append(results, fundingResults...)

	// Phase 6: Batcher & proposer role funding (L1)
	roleFundingResults := checkRoleFunding(ctx, cfg, l1rpc)
	for _, r := range roleFundingResults {
		pr(r)
	}
	results = append(results, roleFundingResults...)

	// Phase 7: Transaction test
	if !cfg.SkipTxTest {
		txResult := checkTxTest(ctx, cfg, l2rpc, l2BlocksOK)
		pr(txResult)
		results = append(results, txResult)
	}

	// Phase 8: Prometheus-based health checks (process liveness, derivation, batcher pipeline, balances)
	promResults := runPrometheusChecks(ctx, cfg)
	for _, r := range promResults {
		pr(r)
	}
	results = append(results, promResults...)

	// Cleanup RPC connections
	if l2rpc != nil {
		l2rpc.client.Close()
	}
	if l1rpc != nil {
		l1rpc.client.Close()
	}

	// Summary always occupies 2 lines (blank + counts).
	printSummary(out, results, overwrite)
	linesWritten += 2

	// Exit code
	for _, r := range results {
		if r.Status == StatusFail {
			return 1, results, linesWritten
		}
	}
	return 0, results, linesWritten
}
