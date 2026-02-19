package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NimbleMarkets/ntcharts/linechart/timeserieslinechart"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/urfave/cli/v2"

	"github.com/jurajpiar/rollup/cmd/rollup-monitor/monitor"
)

func main() {
	app := &cli.App{
		Name:  "rollup-experiment-analysis",
		Usage: "Real-time analysis TUI for rollup experiment CSV output",
		Description: `Watches an experiment output directory for CSV files and displays
live-updating comparison charts. Can be started while experiments are still running
to see results as they stream in.

Charts mirror the rollup-monitor layout: TPS, L2 Tx Cost, L2 Tx Speed,
Txs/Block, Batcher Post Cost, Compression Ratio, and Deposits/Withdrawals.
Multiple runs are overlaid on each chart with distinct colours.`,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:     "dir",
				Aliases:  []string{"d"},
				Usage:    "Experiment output directory to watch",
				Required: true,
			},
			&cli.StringFlag{
				Name:  "poll-interval",
				Usage: "How often to poll CSVs for new rows (e.g. 1s, 500ms)",
				Value: "1s",
			},
		},
		Action: runAnalysis,
	}

	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func runAnalysis(cliCtx *cli.Context) error {
	dir := cliCtx.String("dir")
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("cannot access directory %q: %w", dir, err)
	}

	pollInterval, err := time.ParseDuration(cliCtx.String("poll-interval"))
	if err != nil || pollInterval <= 0 {
		pollInterval = time.Second
	}

	watcher := newStandaloneWatcher(dir, pollInterval)
	go watcher.run()

	model := newStandaloneModel(watcher, dir, pollInterval)
	p := tea.NewProgram(model, tea.WithAltScreen())
	_, err = p.Run()
	watcher.stop()
	return err
}

// ---------------------------------------------------------------------------
// Styles (same as analysis.go in the experiment package)
// ---------------------------------------------------------------------------

var (
	saTitleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("205"))
	saStatusStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("241"))
	saChartBorderStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("62")).
				Padding(0, 0)
	saSelectedChartBorderStyle = lipgloss.NewStyle().
					Border(lipgloss.RoundedBorder()).
					BorderForeground(lipgloss.Color("205")).
					Padding(0, 0)
	saChartLabelStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("99"))
	saAvgStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	saPeakStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("220"))
)

var saRunColors = []lipgloss.Style{
	lipgloss.NewStyle().Foreground(lipgloss.Color("82")),
	lipgloss.NewStyle().Foreground(lipgloss.Color("205")),
	lipgloss.NewStyle().Foreground(lipgloss.Color("39")),
	lipgloss.NewStyle().Foreground(lipgloss.Color("214")),
	lipgloss.NewStyle().Foreground(lipgloss.Color("159")),
	lipgloss.NewStyle().Foreground(lipgloss.Color("196")),
	lipgloss.NewStyle().Foreground(lipgloss.Color("226")),
	lipgloss.NewStyle().Foreground(lipgloss.Color("141")),
}

func saRunColor(runID int) lipgloss.Style {
	idx := (runID - 1) % len(saRunColors)
	if idx < 0 {
		idx = 0
	}
	return saRunColors[idx]
}

// ---------------------------------------------------------------------------
// Chart helpers
// ---------------------------------------------------------------------------

const (
	saNumCharts      = 7
	saDefaultTimeWin = 5 * time.Minute
)

type saChartScale struct {
	yZoom   float64
	timeWin time.Duration
}

func saAdaptiveYFmt(_ int, v float64) string {
	abs := v
	if abs < 0 {
		abs = -abs
	}
	switch {
	case v == 0:
		return "0"
	case abs < 0.01:
		return fmt.Sprintf("%.4f", v)
	case abs < 1:
		return fmt.Sprintf("%.2f", v)
	case abs < 10:
		return fmt.Sprintf("%.1f", v)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

func saUnitYFmt(unit string) func(int, float64) string {
	return func(i int, v float64) string {
		return saAdaptiveYFmt(i, v) + " " + unit
	}
}

func saLastVal(data []monitor.TimeValue, format string) string {
	if len(data) == 0 {
		return "[-]"
	}
	return fmt.Sprintf("["+format+"]", data[len(data)-1].Value)
}

func saFmtVal(v float64, format string) string {
	if v == 0 {
		return "-"
	}
	return fmt.Sprintf(format, v)
}

func saZoomInd(s saChartScale) string {
	yDef := s.yZoom == 1.0
	tDef := s.timeWin == saDefaultTimeWin
	if yDef && tDef {
		return ""
	}
	var p []string
	if !yDef {
		p = append(p, fmt.Sprintf("y:%.1fx", s.yZoom))
	}
	if !tDef {
		p = append(p, fmt.Sprintf("t:%s", saFmtTimeWin(s.timeWin)))
	}
	return strings.Join(p, " ")
}

func saFmtTimeWin(d time.Duration) string {
	if d >= time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	if d >= time.Minute {
		m := int(d.Minutes())
		s := int(d.Seconds()) - m*60
		if s > 0 {
			return fmt.Sprintf("%dm%ds", m, s)
		}
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

func saDataYRange(data []monitor.TimeValue) (float64, float64) {
	if len(data) == 0 {
		return 0, 0
	}
	mn, mx := data[0].Value, data[0].Value
	for _, tv := range data[1:] {
		if tv.Value < mn {
			mn = tv.Value
		}
		if tv.Value > mx {
			mx = tv.Value
		}
	}
	return mn, mx
}

func saDataRange(data []monitor.TimeValue) (minY, maxY float64, earliest, latest time.Time) {
	if len(data) == 0 {
		return
	}
	minY, maxY = data[0].Value, data[0].Value
	earliest, latest = data[0].Time, data[0].Time
	for _, tv := range data[1:] {
		if tv.Value < minY {
			minY = tv.Value
		}
		if tv.Value > maxY {
			maxY = tv.Value
		}
		if tv.Time.Before(earliest) {
			earliest = tv.Time
		}
		if tv.Time.After(latest) {
			latest = tv.Time
		}
	}
	return
}

// saAnalysisEpoch is the fixed reference origin for elapsed-time charts.
var saAnalysisEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

func saElapsedTimeFormatter() func(int, float64) string {
	return func(_ int, v float64) string {
		t := time.Unix(int64(v), 0).UTC()
		elapsed := t.Sub(saAnalysisEpoch)
		if elapsed < 0 {
			elapsed = 0
		}
		totalSecs := int(elapsed.Seconds())
		h := totalSecs / 3600
		m := (totalSecs % 3600) / 60
		s := totalSecs % 60
		if h > 0 {
			return fmt.Sprintf("%d:%02d:%02d", h, m, s)
		}
		return fmt.Sprintf("%d:%02d", m, s)
	}
}

// ---------------------------------------------------------------------------
// CSV Watcher (standalone -- reads experiment CSVs directly)
// ---------------------------------------------------------------------------

// Experiment CSV column name -> index in the canonical header.
var experimentCSVCols = []string{
	"run_id", "t_seconds", "tx_rate", "tx_value", "accounts",
	"deposit_rbtc_rate_s", "deposit_rbtc_value",
	"deposit_erc20_rate_s", "deposit_erc20_value",
	"withdraw_rbtc_rate_s", "withdraw_rbtc_value",
	"withdraw_erc20_rate_s", "withdraw_erc20_value",
	"max_l1_tx_size", "max_channel_duration",
	"max_blocks_per_span_batch", "max_pending_tx",
	"timestamp",
	"l2_block", "l1_block", "tps", "l2_tx_cost_rbtc",
	"l2_tx_speed_s", "l2_tx_count", "l1_tx_count", "posting_freq_s",
	"deposits", "withdrawals", "total_l2_txs", "total_deposits",
	"total_withdrawals", "safe_head_lag", "unsafe_l2", "safe_l2",
	"batcher_post_cost_rbtc", "batcher_data_size_bytes", "compression_ratio",
	"amortized_l1_cost_per_l2_tx", "total_tx_cost_rbtc",
	"compressed_data_per_tx_kb", "raw_data_per_tx_kb",
}

type standaloneWatcher struct {
	dir          string
	pollInterval time.Duration
	stores       map[int]*monitor.MetricsStore
	mu           sync.RWMutex
	offsets      map[string]int64
	totalRows    int
	runIDs       []int
	stopCh       chan struct{}
}

func newStandaloneWatcher(dir string, poll time.Duration) *standaloneWatcher {
	return &standaloneWatcher{
		dir:          dir,
		pollInterval: poll,
		stores:       make(map[int]*monitor.MetricsStore),
		offsets:      make(map[string]int64),
		stopCh:       make(chan struct{}),
	}
}

func (w *standaloneWatcher) stop() {
	select {
	case <-w.stopCh:
	default:
		close(w.stopCh)
	}
}

func (w *standaloneWatcher) getStores() map[int]*monitor.MetricsStore {
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make(map[int]*monitor.MetricsStore, len(w.stores))
	for k, v := range w.stores {
		out[k] = v
	}
	return out
}

func (w *standaloneWatcher) getRunIDs() []int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]int, len(w.runIDs))
	copy(out, w.runIDs)
	return out
}

func (w *standaloneWatcher) getTotalRows() int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.totalRows
}

func (w *standaloneWatcher) run() {
	w.pollFiles()
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			w.pollFiles()
		}
	}
}

func (w *standaloneWatcher) pollFiles() {
	pattern := filepath.Join(w.dir, "experiment_run_*.csv")
	matches, _ := filepath.Glob(pattern)
	sort.Strings(matches)
	for _, path := range matches {
		w.readNewRows(path)
	}
}

func (w *standaloneWatcher) readNewRows(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	offset := w.offsets[path]
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return
		}
	}

	reader := csv.NewReader(f)
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	reader.ReuseRecord = true

	var header []string
	if offset == 0 {
		h, err := reader.Read()
		if err != nil {
			return
		}
		header = make([]string, len(h))
		copy(header, h)
	} else {
		header = experimentCSVCols
	}

	colIdx := make(map[string]int, len(header))
	for i, col := range header {
		colIdx[col] = i
	}

	getFloat := func(row []string, col string) float64 {
		if i, ok := colIdx[col]; ok && i < len(row) {
			v, _ := strconv.ParseFloat(strings.TrimSpace(row[i]), 64)
			return v
		}
		return 0
	}
	getInt := func(row []string, col string) int {
		if i, ok := colIdx[col]; ok && i < len(row) {
			v, _ := strconv.Atoi(strings.TrimSpace(row[i]))
			return v
		}
		return 0
	}

	for {
		row, err := reader.Read()
		if err != nil {
			break
		}
		rowCopy := make([]string, len(row))
		copy(rowCopy, row)

		runID := getInt(rowCopy, "run_id")
		if runID == 0 {
			continue
		}

		// Remap timestamp to elapsed time from run start so multiple
		// runs overlay on the same time axis for visual comparison.
		tSeconds := getFloat(rowCopy, "t_seconds")
		t := saAnalysisEpoch.Add(time.Duration(tSeconds * float64(time.Second)))

		values := map[string]float64{
			"tps":                     getFloat(rowCopy, "tps"),
			"l2_tx_cost_rbtc":         getFloat(rowCopy, "l2_tx_cost_rbtc"),
			"l2_tx_speed_s":           getFloat(rowCopy, "l2_tx_speed_s"),
			"l2_tx_count":             getFloat(rowCopy, "l2_tx_count"),
			"l1_tx_count":             getFloat(rowCopy, "l1_tx_count"),
			"posting_freq_s":          getFloat(rowCopy, "posting_freq_s"),
			"deposits":                getFloat(rowCopy, "deposits"),
			"withdrawals":             getFloat(rowCopy, "withdrawals"),
			"safe_head_lag":           getFloat(rowCopy, "safe_head_lag"),
			"batcher_post_cost_rbtc":  getFloat(rowCopy, "batcher_post_cost_rbtc"),
			"batcher_data_size_bytes": getFloat(rowCopy, "batcher_data_size_bytes"),
			"compression_ratio":       getFloat(rowCopy, "compression_ratio"),
			"l2_block":                getFloat(rowCopy, "l2_block"),
			"l1_block":                getFloat(rowCopy, "l1_block"),
			"total_l2_txs":            getFloat(rowCopy, "total_l2_txs"),
			"total_deposits":          getFloat(rowCopy, "total_deposits"),
			"total_withdrawals":       getFloat(rowCopy, "total_withdrawals"),
			"unsafe_l2":               getFloat(rowCopy, "unsafe_l2"),
			"safe_l2":                 getFloat(rowCopy, "safe_l2"),
		}

		w.mu.Lock()
		store, exists := w.stores[runID]
		if !exists {
			store = monitor.NewMetricsStore(10000)
			w.stores[runID] = store
			w.runIDs = append(w.runIDs, runID)
			sort.Ints(w.runIDs)
		}
		w.totalRows++
		w.mu.Unlock()

		store.IngestExperimentSample(t, values)
	}

	newOffset, _ := f.Seek(0, io.SeekCurrent)
	w.offsets[path] = newOffset
}

// ---------------------------------------------------------------------------
// TUI Model (standalone -- mirrors AnalysisModel from analysis.go)
// ---------------------------------------------------------------------------

type saTickMsg time.Time

type saChartDef struct {
	label   string
	unit    string
	format  string
	extract func(snap monitor.Snapshot) []monitor.TimeValue
	summary func(snap monitor.Snapshot) monitor.SummarySnapshot
}

var saChartDefs = []saChartDef{
	{"TPS", "tx/s", "%.2f",
		func(s monitor.Snapshot) []monitor.TimeValue { return s.TPS },
		func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumTPS }},
	{"L2 Tx Cost (RBTC)", "RBTC", "%.8f",
		func(s monitor.Snapshot) []monitor.TimeValue { return s.L2TxCost },
		func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumL2Cost }},
	{"L2 Tx Speed (s)", "s", "%.2f",
		func(s monitor.Snapshot) []monitor.TimeValue { return s.L2TxSpeed },
		func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumL2Speed }},
	{"Txs / L2 Block", "tx", "%.0f",
		func(s monitor.Snapshot) []monitor.TimeValue { return s.L2TxCount },
		func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumL2Count }},
	{"Batcher Post Cost (RBTC)", "RBTC", "%.8f",
		func(s monitor.Snapshot) []monitor.TimeValue { return s.BatcherPostCost },
		func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumBatcherPostCost }},
	{"Compression Ratio", "", "%.3f",
		func(s monitor.Snapshot) []monitor.TimeValue {
			if len(s.CompressionRatio) > 0 {
				return s.CompressionRatio
			}
			return s.BatcherDataSize
		},
		func(s monitor.Snapshot) monitor.SummarySnapshot {
			if s.SumCompressionRatio.Peak > 0 {
				return s.SumCompressionRatio
			}
			return s.SumBatcherDataSize
		}},
	{"Deposits & Withdrawals", "", "%.0f",
		func(s monitor.Snapshot) []monitor.TimeValue { return append(s.Deposits, s.Withdrawals...) },
		func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumDeposits }},
}

type standaloneModel struct {
	watcher *standaloneWatcher
	dir     string

	charts             [saNumCharts]timeserieslinechart.Model
	width              int
	height             int
	selectedChart      int
	chartScales        [saNumCharts]saChartScale
	pollInterval       time.Duration
	initialZoomApplied bool
	startTime          time.Time
}

func newStandaloneModel(w *standaloneWatcher, dir string, poll time.Duration) standaloneModel {
	m := standaloneModel{
		watcher:      w,
		dir:          dir,
		width:        80,
		height:       40,
		pollInterval: poll,
		startTime:    time.Now(),
	}
	for i := range m.chartScales {
		m.chartScales[i] = saChartScale{yZoom: 1.0, timeWin: saDefaultTimeWin}
	}
	m.initCharts(80, 40)
	return m
}

func (m *standaloneModel) initCharts(w, h int) {
	cw, ch := m.chartSize(w, h)

	for i, def := range saChartDefs {
		opts := []timeserieslinechart.Option{
			timeserieslinechart.WithXLabelFormatter(saElapsedTimeFormatter()),
			timeserieslinechart.WithTimeRange(saAnalysisEpoch, saAnalysisEpoch.Add(saDefaultTimeWin)),
			timeserieslinechart.WithXYSteps(3, 2),
		}
		if def.unit != "" {
			opts = append(opts, timeserieslinechart.WithYLabelFormatter(saUnitYFmt(def.unit)))
		} else {
			opts = append(opts, timeserieslinechart.WithYLabelFormatter(saAdaptiveYFmt))
		}
		m.charts[i] = timeserieslinechart.New(cw, ch, opts...)
	}
}

func (m *standaloneModel) headerHeight(termW int) int {
	runIDs := m.watcher.getRunIDs()
	nRuns := len(runIDs)
	if nRuns == 0 || termW <= 0 {
		return 2
	}
	statusWidth := 45 // approximate "Runs: N   Rows: NNNNN   Elapsed: XXmXXs"
	legendWidth := 3  // "   " prefix
	for _, id := range runIDs {
		legendWidth += len(fmt.Sprintf("Run %d ", id))
	}
	if statusWidth+legendWidth <= termW {
		return 2
	}
	return 3
}

func (m *standaloneModel) chartSize(termW, termH int) (int, int) {
	cols := 2
	chartRows := 4

	chartW := (termW - 8) / cols
	if chartW < 20 {
		chartW = 20
	}

	headerH := m.headerHeight(termW)
	// headerH + chartRows*(chartH + 3 border/title) + log(6) + footer(1)
	overhead := chartRows*3 + headerH + 7
	chartH := (termH - overhead) / chartRows
	if chartH < 3 {
		chartH = 3
	}
	return chartW, chartH
}

func (m standaloneModel) Init() tea.Cmd {
	return tea.Tick(m.pollInterval, func(t time.Time) tea.Msg {
		return saTickMsg(t)
	})
}

func (m standaloneModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		cw, ch := m.chartSize(msg.Width, msg.Height)
		for i := range m.charts {
			m.charts[i].Resize(cw, ch)
		}
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			m.watcher.stop()
			return m, tea.Quit
		case "tab":
			m.selectedChart = (m.selectedChart + 1) % saNumCharts
			return m, nil
		case "shift+tab":
			m.selectedChart = (m.selectedChart - 1 + saNumCharts) % saNumCharts
			return m, nil
		case "+", "=":
			m.chartScales[m.selectedChart].yZoom *= 1.5
			return m, nil
		case "-":
			z := m.chartScales[m.selectedChart].yZoom / 1.5
			if z < 0.1 {
				z = 0.1
			}
			m.chartScales[m.selectedChart].yZoom = z
			return m, nil
		case "[":
			tw := m.chartScales[m.selectedChart].timeWin / 2
			if tw < 10*time.Second {
				tw = 10 * time.Second
			}
			m.chartScales[m.selectedChart].timeWin = tw
			return m, nil
		case "]":
			m.chartScales[m.selectedChart].timeWin *= 2
			return m, nil
		case "0":
			m.chartScales[m.selectedChart] = saChartScale{yZoom: 1.0, timeWin: saDefaultTimeWin}
			return m, nil
		}

	case saTickMsg:
		m.refreshCharts()
		return m, tea.Tick(m.pollInterval, func(t time.Time) tea.Msg {
			return saTickMsg(t)
		})
	}

	return m, nil
}

func (m *standaloneModel) refreshCharts() {
	stores := m.watcher.getStores()
	runIDs := m.watcher.getRunIDs()
	if len(runIDs) == 0 {
		return
	}

	cw, ch := m.chartSize(m.width, m.height)
	for i := range m.charts {
		m.charts[i].Resize(cw, ch)
	}

	snapshots := make(map[int]monitor.Snapshot, len(runIDs))
	for _, id := range runIDs {
		if store, ok := stores[id]; ok {
			snapshots[id] = store.GetSnapshot()
		}
	}

	for _, id := range runIDs {
		color := saRunColor(id)
		label := fmt.Sprintf("Run %d", id)
		for i := range m.charts {
			m.charts[i].SetDataSetStyle(label, color)
		}
	}

	for pi := range m.charts {
		m.charts[pi].ClearAllData()

		if pi == 6 {
			for _, id := range runIDs {
				snap := snapshots[id]
				depLabel := fmt.Sprintf("Run %d Dep", id)
				wdlLabel := fmt.Sprintf("Run %d Wdl", id)
				m.charts[pi].SetDataSetStyle(depLabel, saRunColor(id))
				wdlColor := lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
				if id > 1 {
					wdlColor = lipgloss.NewStyle().Foreground(lipgloss.Color("208"))
				}
				m.charts[pi].SetDataSetStyle(wdlLabel, wdlColor)
				for _, tv := range snap.Deposits {
					m.charts[pi].PushDataSet(depLabel, timeserieslinechart.TimePoint{Time: tv.Time, Value: tv.Value})
				}
				for _, tv := range snap.Withdrawals {
					m.charts[pi].PushDataSet(wdlLabel, timeserieslinechart.TimePoint{Time: tv.Time, Value: tv.Value})
				}
			}
		} else {
			def := saChartDefs[pi]
			for _, id := range runIDs {
				snap := snapshots[id]
				label := fmt.Sprintf("Run %d", id)
				for _, tv := range def.extract(snap) {
					m.charts[pi].PushDataSet(label, timeserieslinechart.TimePoint{Time: tv.Time, Value: tv.Value})
				}
			}
		}
	}

	if !m.initialZoomApplied {
		m.autoFitTimeWindow(snapshots, runIDs)
	}

	for i := range m.charts {
		var allData []monitor.TimeValue
		for _, id := range runIDs {
			snap := snapshots[id]
			if i == 6 {
				allData = append(allData, snap.Deposits...)
				allData = append(allData, snap.Withdrawals...)
			} else {
				allData = append(allData, saChartDefs[i].extract(snap)...)
			}
		}
		m.applyChartZoom(&m.charts[i], m.chartScales[i], allData)
	}
}

func (m *standaloneModel) autoFitTimeWindow(snapshots map[int]monitor.Snapshot, runIDs []int) {
	var earliest, latest time.Time
	found := false
	for _, id := range runIDs {
		snap := snapshots[id]
		for _, series := range [][]monitor.TimeValue{
			snap.TPS, snap.L2TxCost, snap.L2TxSpeed, snap.L2TxCount,
			snap.BatcherPostCost, snap.BatcherDataSize, snap.CompressionRatio,
			snap.Deposits, snap.Withdrawals,
		} {
			if len(series) == 0 {
				continue
			}
			if !found || series[0].Time.Before(earliest) {
				earliest = series[0].Time
			}
			if !found || series[len(series)-1].Time.After(latest) {
				latest = series[len(series)-1].Time
			}
			found = true
		}
	}
	if !found {
		return
	}
	m.initialZoomApplied = true
	span := latest.Sub(earliest)
	if span <= saDefaultTimeWin {
		return
	}
	fitWin := span + span/10
	for i := range m.chartScales {
		m.chartScales[i].timeWin = fitWin
	}
}

func (m *standaloneModel) applyChartZoom(chart *timeserieslinechart.Model, scale saChartScale, data []monitor.TimeValue) {
	minY, maxY, dataEarliest, dataLatest := saDataRange(data)

	latest := dataLatest
	if latest.IsZero() {
		latest = saAnalysisEpoch.Add(scale.timeWin)
	}
	earliest := latest.Add(-scale.timeWin)
	if !dataEarliest.IsZero() && dataEarliest.Before(earliest) {
		earliest = dataEarliest
	}
	chart.SetTimeRange(earliest, latest)
	chart.SetViewTimeRange(latest.Add(-scale.timeWin), latest)

	if len(data) == 0 {
		return
	}
	mid := (minY + maxY) / 2
	half := (maxY - minY) / 2
	if half < 1e-9 {
		half = 1.0
	}
	adj := half / scale.yZoom
	lo := mid - adj
	if lo < 0 {
		lo = 0
	}
	chart.SetYRange(lo, mid+adj)
	chart.SetViewYRange(lo, mid+adj)
}

func (m standaloneModel) View() string {
	stores := m.watcher.getStores()
	runIDs := m.watcher.getRunIDs()
	totalRows := m.watcher.getTotalRows()

	cw, _ := m.chartSize(m.width, m.height)

	elapsed := time.Since(m.startTime).Round(time.Second)
	dirName := filepath.Base(m.dir)
	headerLine1 := saTitleStyle.Render(fmt.Sprintf("Experiment Analysis   Dir: %s", dirName))

	var legendParts []string
	for _, id := range runIDs {
		legendParts = append(legendParts, saRunColor(id).Render(fmt.Sprintf("Run %d", id)))
	}
	headerLine2 := saStatusStyle.Render(fmt.Sprintf("Runs: %d   Rows: %d   Elapsed: %s", len(runIDs), totalRows, elapsed))
	if len(legendParts) > 0 {
		legendStr := strings.Join(legendParts, " ")
		combined := headerLine2 + "   " + legendStr
		if lipgloss.Width(combined) <= m.width {
			headerLine2 = combined
		} else {
			headerLine2 += "\n" + legendStr
		}
	}
	header := headerLine1 + "\n" + headerLine2

	snapshots := make(map[int]monitor.Snapshot, len(runIDs))
	for _, id := range runIDs {
		if store, ok := stores[id]; ok {
			snapshots[id] = store.GetSnapshot()
		}
	}

	renderPanel := func(chartIdx int) string {
		def := saChartDefs[chartIdx]
		chart := &m.charts[chartIdx]
		chart.DrawAll()

		var lastVals []string
		for _, id := range runIDs {
			snap := snapshots[id]
			data := def.extract(snap)
			style := saRunColor(id)
			lastVals = append(lastVals, style.Render(fmt.Sprintf("R%d:%s", id, saLastVal(data, def.format))))
		}
		title := saChartLabelStyle.Render(fmt.Sprintf(" %s ", def.label))
		if len(lastVals) > 0 {
			title += strings.Join(lastVals, " ")
		}
		var allData []monitor.TimeValue
		for _, id := range runIDs {
			allData = append(allData, def.extract(snapshots[id])...)
		}
		if len(allData) > 0 {
			_, mx := saDataYRange(allData)
			title += " " + saPeakStyle.Render(fmt.Sprintf("peak:%s", saFmtVal(mx, def.format)))
		}
		if zi := saZoomInd(m.chartScales[chartIdx]); zi != "" {
			title += " " + saStatusStyle.Render(zi)
		}
		content := chart.View()
		border := saChartBorderStyle
		if chartIdx == m.selectedChart {
			border = saSelectedChartBorderStyle
		}
		return border.Width(cw + 2).Render(title + "\n" + content)
	}

	row1 := lipgloss.JoinHorizontal(lipgloss.Top, renderPanel(0), renderPanel(1))
	row2 := lipgloss.JoinHorizontal(lipgloss.Top, renderPanel(2), renderPanel(3))
	row3 := lipgloss.JoinHorizontal(lipgloss.Top, renderPanel(4), renderPanel(5))

	depChart := &m.charts[6]
	depChart.DrawAll()
	depTitle := saChartLabelStyle.Render(" Deposits & Withdrawals ")
	if zi := saZoomInd(m.chartScales[6]); zi != "" {
		depTitle += " " + saStatusStyle.Render(zi)
	}
	depBorder := saChartBorderStyle
	if m.selectedChart == 6 {
		depBorder = saSelectedChartBorderStyle
	}
	depPanel := depBorder.Width(cw*2 + 6).Render(depTitle + "\n" + depChart.View())

	summary := m.renderSummary(snapshots, runIDs)
	footer := saStatusStyle.Render("q: quit   Tab: cycle chart   +/-: Y-zoom   [/]: time zoom   0: reset zoom")

	parts := []string{header, row1, row2, row3, depPanel}
	if summary != "" {
		parts = append(parts, summary)
	}
	parts = append(parts, footer)
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (m standaloneModel) renderSummary(snapshots map[int]monitor.Snapshot, runIDs []int) string {
	if len(runIDs) == 0 {
		return ""
	}

	type metricDef struct {
		name   string
		format string
		fn     func(s monitor.Snapshot) monitor.SummarySnapshot
	}
	mets := []metricDef{
		{"TPS", "%.2f", func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumTPS }},
		{"L2 Cost", "%.8f", func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumL2Cost }},
		{"Batcher Cost", "%.8f", func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumBatcherPostCost }},
		{"Compression", "%.3f", func(s monitor.Snapshot) monitor.SummarySnapshot { return s.SumCompressionRatio }},
	}

	pad := func(s string, w int) string {
		if len(s) > w {
			s = s[:w]
		}
		return fmt.Sprintf("%-*s", w, s)
	}

	colW := 14
	hdr := []string{pad("Metric", colW)}
	for _, id := range runIDs {
		hdr = append(hdr, pad(fmt.Sprintf("R%d Peak", id), colW), pad(fmt.Sprintf("R%d Avg", id), colW))
	}
	var lines []string
	lines = append(lines, saChartLabelStyle.Render(strings.Join(hdr, " ")))

	for _, met := range mets {
		var row []string
		row = append(row, pad(met.name, colW))
		for _, id := range runIDs {
			snap := snapshots[id]
			sum := met.fn(snap)
			row = append(row,
				saRunColor(id).Render(pad(saFmtVal(sum.Peak, met.format), colW)),
				saAvgStyle.Render(pad(saFmtVal(sum.Avg, met.format), colW)),
			)
		}
		lines = append(lines, strings.Join(row, " "))
	}
	return strings.Join(lines, "\n")
}
