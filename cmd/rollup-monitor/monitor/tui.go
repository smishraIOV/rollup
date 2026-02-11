package monitor

import (
	"fmt"
	"strings"
	"time"

	"github.com/NimbleMarkets/ntcharts/linechart/timeserieslinechart"
	"github.com/charmbracelet/lipgloss"

	tea "github.com/charmbracelet/bubbletea"
)

// Chart panel labels.
const (
	labelTPS             = "TPS"
	labelL2TxCost        = "L2 Tx Cost (RBTC)"
	labelL2TxSpeed       = "L2 Tx Speed (s)"
	labelL2TxCount       = "Txs / L2 Block"
	labelBatcherPostCost = "Batcher Post Cost (RBTC)"
	labelBatcherData     = "Batch Data (bytes)"
	labelDeposits        = "Deposits & Withdrawals"
)

// logLines is the number of visible log entries in the Action Log panel.
const logLines = 3

// Keyboard message types
type tickMsg time.Time

// defaultMaxTrafficRate is the fallback cap before theoretical max TPS is known.
const defaultMaxTrafficRate = 100_000

// Styles
var (
	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("205"))
	statusStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("241"))
	chartBorderStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("62")).
				Padding(0, 0)
	chartLabelStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("99"))
	logBorderStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("240")).
			Padding(0, 1)
	logLabelStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("214"))
	logTimeStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("241"))
	logMsgStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("252"))
	logErrorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("196"))
	depositColor  = lipgloss.NewStyle().Foreground(lipgloss.Color("82"))  // green
	withdrawColor = lipgloss.NewStyle().Foreground(lipgloss.Color("196")) // red
	avgStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("244")) // dim grey
	peakStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("220")) // gold
	costStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("159")) // light cyan

	// Batcher status indicator styles
	batcherOKStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("82"))  // green
	batcherWarnStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214")) // yellow/orange
	batcherErrStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196")) // red
	batcherUnknownStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))            // dim grey
)

// Model is the Bubble Tea model for the monitor TUI.
type Model struct {
	cfg     *Config
	metrics *MetricsStore

	// Charts (7 panels: deposits+withdrawals share one)
	chartTPS             timeserieslinechart.Model
	chartL2TxCost        timeserieslinechart.Model
	chartL2TxSpeed       timeserieslinechart.Model
	chartL2TxCount       timeserieslinechart.Model
	chartBatcherPostCost timeserieslinechart.Model
	chartBatcherData     timeserieslinechart.Model
	chartDeposits        timeserieslinechart.Model // has "deposits" and "withdrawals" data sets

	// Terminal dimensions
	width, height int

	// Traffic simulator state
	trafficOn       bool
	trafficRate     float64
	trafficAccounts int // target number of sender accounts

	// Collector references (set after Init)
	collector  *Collector
	trafficSim *TrafficSimulator
	l1Sender   *L1Sender
}

// NewModel creates a new TUI Model.
func NewModel(cfg *Config, metrics *MetricsStore) Model {
	numAccounts := cfg.TrafficAccounts
	if numAccounts <= 0 {
		numAccounts = 1
	}
	m := Model{
		cfg:             cfg,
		metrics:         metrics,
		width:           80,
		height:          40,
		trafficRate:     cfg.TrafficRate,
		trafficAccounts: numAccounts,
	}
	m.initCharts(80, 40)
	return m
}

// SetCollector sets the collector for the TUI.
func (m *Model) SetCollector(c *Collector) {
	m.collector = c
}

// SetTrafficSimulator sets the traffic simulator for the TUI.
func (m *Model) SetTrafficSimulator(ts *TrafficSimulator) {
	m.trafficSim = ts
}

// SetL1Sender sets the L1 sender for the TUI.
func (m *Model) SetL1Sender(s *L1Sender) {
	m.l1Sender = s
}

func (m *Model) initCharts(w, h int) {
	cw, ch := m.chartSize(w, h)

	now := time.Now()
	opts := func() []timeserieslinechart.Option {
		return []timeserieslinechart.Option{
			timeserieslinechart.WithXLabelFormatter(timeserieslinechart.HourTimeLabelFormatter()),
			timeserieslinechart.WithTimeRange(now.Add(-5*time.Minute), now),
			timeserieslinechart.WithXYSteps(3, 2),
		}
	}

	m.chartTPS = timeserieslinechart.New(cw, ch, opts()...)
	m.chartL2TxCost = timeserieslinechart.New(cw, ch, opts()...)
	m.chartL2TxSpeed = timeserieslinechart.New(cw, ch, opts()...)
	m.chartL2TxCount = timeserieslinechart.New(cw, ch, opts()...)
	m.chartBatcherPostCost = timeserieslinechart.New(cw, ch, opts()...)
	m.chartBatcherData = timeserieslinechart.New(cw, ch, opts()...)
	m.chartDeposits = timeserieslinechart.New(cw, ch, opts()...)
	m.chartDeposits.SetDataSetStyle("deposits", depositColor)
	m.chartDeposits.SetDataSetStyle("withdrawals", withdrawColor)
}

// chartSize calculates the width and height for each chart panel.
func (m *Model) chartSize(termW, termH int) (int, int) {
	cols := 2
	chartRows := 4 // 3 paired rows + 1 deposits row

	chartW := (termW - 4) / cols
	if chartW < 20 {
		chartW = 20
	}

	// Precise height budget:
	//   header:    3 lines (block info + balances/pending + costs/maxTPS)
	//   per chart row: chartH + 3 (2 border + 1 title)
	//   log panel: logLines + 3 (2 border + 1 title)
	//   footer:    1 line
	// Total = 3 + chartRows*(chartH+3) + (logLines+3) + 1
	//       = chartRows*chartH + chartRows*3 + logLines + 7
	// Solve: chartH = (termH - chartRows*3 - logLines - 7) / chartRows
	overhead := chartRows*3 + logLines + 7
	chartH := (termH - overhead) / chartRows
	if chartH < 3 {
		chartH = 3
	}
	return chartW, chartH
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd {
	return tea.Tick(m.cfg.PollInterval, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		cw, ch := m.chartSize(msg.Width, msg.Height)
		m.chartTPS.Resize(cw, ch)
		m.chartL2TxCost.Resize(cw, ch)
		m.chartL2TxSpeed.Resize(cw, ch)
		m.chartL2TxCount.Resize(cw, ch)
		m.chartBatcherPostCost.Resize(cw, ch)
		m.chartBatcherData.Resize(cw, ch)
		m.chartDeposits.Resize(cw, ch)
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "t":
			m.trafficOn = !m.trafficOn
			if m.trafficSim != nil {
				if m.trafficOn {
					m.trafficSim.SetNumAccounts(m.trafficAccounts)
					m.metrics.AppendLog("[key] starting traffic at %.0f tx/s, %d accounts", m.trafficRate, m.trafficAccounts)
					m.metrics.SetTrafficContext(m.trafficContextStr())
					m.trafficSim.Start(m.trafficRate)
				} else {
					m.metrics.AppendLog("[key] stopping traffic")
					m.metrics.SetTrafficContext("traffic OFF")
					m.trafficSim.Stop()
				}
			} else {
				m.metrics.AppendLog("[key] traffic simulator not available (no private key?)")
			}
			return m, nil
		case "d":
			if m.l1Sender != nil {
				m.metrics.AppendLog("[key] triggering L1 deposit...")
				go m.l1Sender.Deposit()
			} else {
				m.metrics.AppendLog("[key] deposit not available (no private key or rollup config?)")
			}
			return m, nil
		case "w":
			if m.l1Sender != nil {
				m.metrics.AppendLog("[key] triggering L2 withdrawal...")
				go m.l1Sender.Withdraw()
			} else {
				m.metrics.AppendLog("[key] withdrawal not available (no private key or rollup config?)")
			}
			return m, nil
		case "u":
			if m.l1Sender != nil {
				m.metrics.AppendLog("[key] triggering USDRIF deposit...")
				go m.l1Sender.DepositUSDRIF()
			} else {
				m.metrics.AppendLog("[key] USDRIF deposit not available (no private key or rollup config?)")
			}
			return m, nil
		case "+", "=":
			step := rateStep(m.trafficRate)
			m.trafficRate += step
			maxRate := m.maxTrafficRate()
			if m.trafficRate > maxRate {
				m.trafficRate = maxRate
			}
			if m.trafficOn && m.trafficSim != nil {
				m.trafficSim.SetRate(m.trafficRate)
				m.metrics.SetTrafficContext(m.trafficContextStr())
			}
			m.metrics.AppendLog("[key] traffic rate -> %.0f tx/s", m.trafficRate)
			return m, nil
		case "-":
			step := rateStep(m.trafficRate)
			m.trafficRate -= step
			if m.trafficRate < 0 {
				m.trafficRate = 0
			}
			if m.trafficOn && m.trafficSim != nil {
				m.trafficSim.SetRate(m.trafficRate)
				m.metrics.SetTrafficContext(m.trafficContextStr())
			}
			m.metrics.AppendLog("[key] traffic rate -> %.0f tx/s", m.trafficRate)
			return m, nil
		case "]":
			step := int(rateStep(float64(m.trafficAccounts)))
			m.trafficAccounts += step
			if m.trafficSim != nil {
				m.trafficSim.SetNumAccounts(m.trafficAccounts)
			}
			m.metrics.AppendLog("[key] traffic accounts -> %d", m.trafficAccounts)
			if m.trafficOn {
				m.metrics.SetTrafficContext(m.trafficContextStr())
			}
			return m, nil
		case "[":
			step := int(rateStep(float64(m.trafficAccounts)))
			m.trafficAccounts -= step
			if m.trafficAccounts < 1 {
				m.trafficAccounts = 1
			}
			if m.trafficSim != nil {
				m.trafficSim.SetNumAccounts(m.trafficAccounts)
			}
			m.metrics.AppendLog("[key] traffic accounts -> %d", m.trafficAccounts)
			if m.trafficOn {
				m.metrics.SetTrafficContext(m.trafficContextStr())
			}
			return m, nil
		}

	case tickMsg:
		m.refreshCharts()
		return m, tea.Tick(m.cfg.PollInterval, func(t time.Time) tea.Msg {
			return tickMsg(t)
		})
	}

	return m, nil
}

// refreshCharts reads the latest snapshot from the metrics store and replaces
// all chart data. Each tick we clear and re-push to avoid duplicating data.
func (m *Model) refreshCharts() {
	snap := m.metrics.GetSnapshot()

	m.replaceSeries(&m.chartTPS, snap.TPS)
	m.replaceSeries(&m.chartL2TxCost, snap.L2TxCost)
	m.replaceSeries(&m.chartL2TxSpeed, snap.L2TxSpeed)
	m.replaceSeries(&m.chartL2TxCount, snap.L2TxCount)
	m.replaceSeries(&m.chartBatcherPostCost, snap.BatcherPostCost)

	// For batcher data chart: prefer compression ratio if available, else data size
	if len(snap.CompressionRatio) > 0 {
		m.replaceSeries(&m.chartBatcherData, snap.CompressionRatio)
	} else {
		m.replaceSeries(&m.chartBatcherData, snap.BatcherDataSize)
	}

	m.chartDeposits.ClearAllData()
	for _, tv := range snap.Deposits {
		m.chartDeposits.PushDataSet("deposits", timeserieslinechart.TimePoint{
			Time:  tv.Time,
			Value: tv.Value,
		})
	}
	for _, tv := range snap.Withdrawals {
		m.chartDeposits.PushDataSet("withdrawals", timeserieslinechart.TimePoint{
			Time:  tv.Time,
			Value: tv.Value,
		})
	}
}

// replaceSeries clears the chart's data and re-pushes from the snapshot.
func (m *Model) replaceSeries(chart *timeserieslinechart.Model, data []TimeValue) {
	chart.ClearAllData()
	for _, tv := range data {
		chart.Push(timeserieslinechart.TimePoint{
			Time:  tv.Time,
			Value: tv.Value,
		})
	}
}

// View implements tea.Model.
func (m Model) View() string {
	snap := m.metrics.GetSnapshot()
	cw, _ := m.chartSize(m.width, m.height)

	// Header line 1: block info + counters
	l2Info := fmt.Sprintf("L2: #%d", snap.LatestL2Block)
	if snap.SafeL2 > 0 {
		lag := uint64(0)
		if snap.UnsafeL2 > snap.SafeL2 {
			lag = snap.UnsafeL2 - snap.SafeL2
		}
		if snap.SafeHeadVel > 0 {
			// sequencer block time is ~2s, so production rate is ~0.5 blocks/s
			const sequencerRate = 0.5
			netRate := snap.SafeHeadVel - sequencerRate
			if netRate > 0 {
				etaSecs := float64(lag) / netRate
				l2Info = fmt.Sprintf("L2: #%d (safe: #%d, lag: %d -, ETA: %s)", snap.LatestL2Block, snap.SafeL2, lag, fmtDuration(etaSecs))
			} else {
				l2Info = fmt.Sprintf("L2: #%d (safe: #%d, lag: %d +)", snap.LatestL2Block, snap.SafeL2, lag)
			}
		} else {
			l2Info = fmt.Sprintf("L2: #%d (safe: #%d, lag: %d)", snap.LatestL2Block, snap.SafeL2, lag)
		}
	}
	headerLine1 := titleStyle.Render(fmt.Sprintf(
		"Rollup Monitor  |  L1: #%d  %s  |  L2 Txs: %d  Dep: %d  Wdl: %d",
		snap.LatestL1Block, l2Info, snap.TotalL2Txs,
		snap.TotalDeposits, snap.TotalWithdrawals,
	))

	// Header line 2: balances, pending, batcher status
	balStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	pendStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("215"))
	batcherStr := renderBatcherStatus(snap)
	headerLine2 := fmt.Sprintf(
		"%s  L1: %.4f  L2: %.4f RBTC   %s  L1: %d  L2: %d   %s",
		balStyle.Render("Bal"),
		snap.L1Balance, snap.L2Balance,
		pendStyle.Render("Pending"),
		snap.L1PendingTxs, snap.L2PendingTxs,
		batcherStr,
	)

	// Header line 3: costs, theoretical max TPS, compression
	headerLine3 := renderCostLine(snap)

	header := headerLine1 + "\n" + headerLine2 + "\n" + headerLine3

	// Render each chart panel with current value, avg, and peak
	renderPanel := func(chart *timeserieslinechart.Model, label string, data []TimeValue, sum SummarySnapshot, fmt0 string) string {
		chart.DrawAll()
		last := lastValueStr(data, fmt0)
		avgStr := avgStyle.Render(fmt.Sprintf("avg:%s", fmtSummaryVal(sum.Avg, fmt0)))
		pkStr := peakStyle.Render(fmt.Sprintf("peak:%s", fmtSummaryVal(sum.Peak, fmt0)))
		title := chartLabelStyle.Render(fmt.Sprintf(" %s %s", label, last)) + " " + avgStr + " " + pkStr
		content := chart.View()
		bordered := chartBorderStyle.Width(cw + 2).Render(title + "\n" + content)
		return bordered
	}

	// Row 1: TPS | L2 Tx Cost
	row1 := lipgloss.JoinHorizontal(lipgloss.Top,
		renderPanel(&m.chartTPS, labelTPS, snap.TPS, snap.SumTPS, "%.2f"),
		renderPanel(&m.chartL2TxCost, labelL2TxCost, snap.L2TxCost, snap.SumL2Cost, "%.8f"),
	)

	// Row 2: L2 Tx Speed | Txs per L2 Block
	row2 := lipgloss.JoinHorizontal(lipgloss.Top,
		renderPanel(&m.chartL2TxSpeed, labelL2TxSpeed, snap.L2TxSpeed, snap.SumL2Speed, "%.2f"),
		renderPanel(&m.chartL2TxCount, labelL2TxCount, snap.L2TxCount, snap.SumL2Count, "%.0f"),
	)

	// Row 3: Batcher Post Cost | Batcher Data Size / Compression Ratio
	batcherDataLabel := labelBatcherData
	batcherDataSeries := snap.BatcherDataSize
	batcherDataSum := snap.SumBatcherDataSize
	batcherDataFmt := "%.0f"
	if len(snap.CompressionRatio) > 0 {
		batcherDataLabel = "Compression Ratio"
		batcherDataSeries = snap.CompressionRatio
		batcherDataSum = snap.SumCompressionRatio
		batcherDataFmt = "%.3f"
	}
	row3 := lipgloss.JoinHorizontal(lipgloss.Top,
		renderPanel(&m.chartBatcherPostCost, labelBatcherPostCost, snap.BatcherPostCost, snap.SumBatcherPostCost, "%.8f"),
		renderPanel(&m.chartBatcherData, batcherDataLabel, batcherDataSeries, batcherDataSum, batcherDataFmt),
	)

	// Row 4: Deposits & Withdrawals
	m.chartDeposits.DrawAll()
	depLast := lastValueStr(snap.Deposits, "%.0f")
	wdLast := lastValueStr(snap.Withdrawals, "%.0f")
	depTitle := chartLabelStyle.Render(fmt.Sprintf(
		" %s  D:%s W:%s",
		labelDeposits, depLast, wdLast,
	))
	depContent := m.chartDeposits.View()
	depPanel := chartBorderStyle.Width(cw*2 + 4).Render(depTitle + "\n" + depContent)

	// Action Log panel: show last N log entries
	logPanel := m.renderLogPanel(snap, cw*2+4)

	// Footer: status bar
	trafficStr := "OFF"
	if m.trafficOn && m.trafficSim != nil {
		target, ready := m.trafficSim.NumAccounts()
		trafficStr = fmt.Sprintf("ON (%.0f tx/s, %d/%d accts)", m.trafficRate, ready, target)
	} else if m.trafficOn {
		trafficStr = fmt.Sprintf("ON (%.0f tx/s, %d accts)", m.trafficRate, m.trafficAccounts)
	}
	footer := statusStyle.Render(fmt.Sprintf(
		"%s  |  Traffic: %s  |  q: quit  t: traffic  +/-: rate  [/]: accts  d/w/u: bridge",
		snap.Status, trafficStr,
	))

	return lipgloss.JoinVertical(lipgloss.Left,
		header,
		row1,
		row2,
		row3,
		depPanel,
		logPanel,
		footer,
	)
}

// renderCostLine renders the third header line with costs, theoretical max TPS, and compression.
func renderCostLine(snap Snapshot) string {
	var parts []string

	// Theoretical max TPS
	if snap.TheoreticalMaxTPS > 0 {
		parts = append(parts, costStyle.Render(fmt.Sprintf("MaxTPS(theory): %.0f", snap.TheoreticalMaxTPS)))
	}

	// Bridge deposit cost (RBTC)
	if snap.LastDepositCostRBTC > 0 {
		parts = append(parts, costStyle.Render(fmt.Sprintf("DepCost: %.6f RBTC", snap.LastDepositCostRBTC)))
	}

	// Exit cost without dispute (prove + finalize)
	if snap.ExitCostRBTC > 0 {
		parts = append(parts, costStyle.Render(fmt.Sprintf("ExitCost: %.6f RBTC (P:%.6f F:%.6f)",
			snap.ExitCostRBTC, snap.LastProveCostRBTC, snap.LastFinalizeCostRBTC)))
	}

	// USDRIF bridge cost
	if snap.LastUSDRIFDepositCostRBTC > 0 {
		parts = append(parts, costStyle.Render(fmt.Sprintf("USDRIF DepCost: %.6f RBTC", snap.LastUSDRIFDepositCostRBTC)))
	}

	if len(parts) == 0 {
		return costStyle.Render("Costs: (run d/w/u to measure bridge/exit costs)")
	}
	return strings.Join(parts, "  |  ")
}

// renderLogPanel renders the action log as a bordered panel.
func (m Model) renderLogPanel(snap Snapshot, width int) string {
	entries := snap.Log

	// Show the most recent entries
	start := 0
	if len(entries) > logLines {
		start = len(entries) - logLines
	}

	var lines []string
	for _, entry := range entries[start:] {
		ts := logTimeStyle.Render(entry.Time.Format("15:04:05"))
		msg := entry.Message
		// Color errors/warnings
		style := logMsgStyle
		if strings.Contains(msg, "error") || strings.Contains(msg, "FAILED") || strings.Contains(msg, "STALE") {
			style = logErrorStyle
		} else if strings.Contains(msg, "WARNING") || strings.Contains(msg, "SLOW") {
			style = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
		}
		lines = append(lines, fmt.Sprintf("%s %s", ts, style.Render(msg)))
	}

	if len(lines) == 0 {
		lines = append(lines, logTimeStyle.Render("  (no actions yet -- press t/d/w/u to interact)"))
	}

	// Pad to logLines for stable layout
	for len(lines) < logLines {
		lines = append(lines, "")
	}

	content := strings.Join(lines, "\n")
	title := logLabelStyle.Render(" Action Log")
	return logBorderStyle.Width(width).Render(title + "\n" + content)
}

// renderBatcherStatus returns a styled batcher status string for the header.
func renderBatcherStatus(snap Snapshot) string {
	if snap.BatcherStaleness < 0 {
		return batcherUnknownStyle.Render("Batcher: UNKNOWN (no posts detected)")
	}
	secs := snap.BatcherStaleness
	if secs < 120 {
		return batcherOKStyle.Render(fmt.Sprintf("Batcher: OK (last post %.0fs ago)", secs))
	}
	if secs < 300 {
		return batcherWarnStyle.Render(fmt.Sprintf("Batcher: SLOW (no posts in %.0fs)", secs))
	}
	return batcherErrStyle.Render(fmt.Sprintf("Batcher: STALE (no posts in %.0fs)", secs))
}

// lastValueStr returns the formatted last value from a series, or "-" if empty.
func lastValueStr(data []TimeValue, format string) string {
	if len(data) == 0 {
		return "[-]"
	}
	return fmt.Sprintf("["+format+"]", data[len(data)-1].Value)
}

// fmtSummaryVal formats a summary value, returning "-" for zero.
func fmtSummaryVal(v float64, format string) string {
	if v == 0 {
		return "-"
	}
	return fmt.Sprintf(format, v)
}

// fmtDuration formats seconds into a human-readable duration like "1h23m" or "2d5h".
func fmtDuration(seconds float64) string {
	if seconds < 0 {
		return "-"
	}
	s := int(seconds)
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	if s < 3600 {
		return fmt.Sprintf("%dm%ds", s/60, s%60)
	}
	if s < 86400 {
		return fmt.Sprintf("%dh%dm", s/3600, (s%3600)/60)
	}
	return fmt.Sprintf("%dd%dh", s/86400, (s%86400)/3600)
}

// rateStep returns the increment/decrement step size for the traffic rate,
// scaling logarithmically so that low rates change by 1 and high rates change faster.
func rateStep(current float64) float64 {
	switch {
	case current >= 10000:
		return 1000
	case current >= 1000:
		return 100
	case current >= 100:
		return 10
	default:
		return 1
	}
}

// trafficContextStr returns a context string for metrics annotation (e.g. peak labels).
func (m *Model) trafficContextStr() string {
	if m.trafficSim != nil {
		target, ready := m.trafficSim.NumAccounts()
		return fmt.Sprintf("traffic ON @ %.0f tx/s, %d/%d accts", m.trafficRate, ready, target)
	}
	return fmt.Sprintf("traffic ON @ %.0f tx/s, %d accts", m.trafficRate, m.trafficAccounts)
}

// maxTrafficRate returns the dynamic maximum traffic rate. If theoretical max TPS
// has been computed from the chain's gas limit, that value is used as the cap.
// Otherwise falls back to defaultMaxTrafficRate.
func (m *Model) maxTrafficRate() float64 {
	snap := m.metrics.GetSnapshot()
	if snap.TheoreticalMaxTPS > 0 {
		return snap.TheoreticalMaxTPS
	}
	return defaultMaxTrafficRate
}
