package monitor

import (
	"fmt"
	"io"
	"sync"
	"time"
)

// TimeValue is a single data point with a timestamp and a float64 value.
type TimeValue struct {
	Time  time.Time
	Value float64
}

// RingBuffer is a fixed-capacity circular buffer of TimeValue entries.
type RingBuffer struct {
	data []TimeValue
	cap  int
	pos  int  // next write position
	full bool // true once we've wrapped around
}

// NewRingBuffer creates a ring buffer with the given capacity.
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = 100
	}
	return &RingBuffer{
		data: make([]TimeValue, capacity),
		cap:  capacity,
	}
}

// Add appends a data point. If the buffer is full, the oldest entry is overwritten.
func (rb *RingBuffer) Add(tv TimeValue) {
	rb.data[rb.pos] = tv
	rb.pos++
	if rb.pos >= rb.cap {
		rb.pos = 0
		rb.full = true
	}
}

// Entries returns all stored entries in chronological order (oldest first).
func (rb *RingBuffer) Entries() []TimeValue {
	if !rb.full {
		out := make([]TimeValue, rb.pos)
		copy(out, rb.data[:rb.pos])
		return out
	}
	out := make([]TimeValue, rb.cap)
	copy(out, rb.data[rb.pos:])
	copy(out[rb.cap-rb.pos:], rb.data[:rb.pos])
	return out
}

// Len returns the number of stored entries.
func (rb *RingBuffer) Len() int {
	if rb.full {
		return rb.cap
	}
	return rb.pos
}

// Last returns the most recently added entry, or zero TimeValue if empty.
func (rb *RingBuffer) Last() (TimeValue, bool) {
	if rb.pos == 0 && !rb.full {
		return TimeValue{}, false
	}
	idx := rb.pos - 1
	if idx < 0 {
		idx = rb.cap - 1
	}
	return rb.data[idx], true
}

// LogEntry is a timestamped log message.
type LogEntry struct {
	Time    time.Time
	Message string
}

// LogBuffer is a fixed-capacity circular buffer for log entries.
type LogBuffer struct {
	data []LogEntry
	cap  int
	pos  int
	full bool
}

// NewLogBuffer creates a log buffer with the given capacity.
func NewLogBuffer(capacity int) *LogBuffer {
	if capacity <= 0 {
		capacity = 50
	}
	return &LogBuffer{
		data: make([]LogEntry, capacity),
		cap:  capacity,
	}
}

// Add appends a log entry.
func (lb *LogBuffer) Add(entry LogEntry) {
	lb.data[lb.pos] = entry
	lb.pos++
	if lb.pos >= lb.cap {
		lb.pos = 0
		lb.full = true
	}
}

// Entries returns all stored entries in chronological order (oldest first).
func (lb *LogBuffer) Entries() []LogEntry {
	if !lb.full {
		out := make([]LogEntry, lb.pos)
		copy(out, lb.data[:lb.pos])
		return out
	}
	out := make([]LogEntry, lb.cap)
	copy(out, lb.data[lb.pos:])
	copy(out[lb.cap-lb.pos:], lb.data[:lb.pos])
	return out
}

// MetricSummary tracks the running peak and average for a single metric.
type MetricSummary struct {
	Peak     float64
	PeakTime time.Time
	PeakCtx  string // context when peak occurred (e.g. "traffic ON @ 96 tx/s")

	Sum          float64
	Count        int64
	NonZeroSum   float64
	NonZeroCount int64
}

// Average returns the running average (including zeros).
func (s *MetricSummary) Average() float64 {
	if s.Count == 0 {
		return 0
	}
	return s.Sum / float64(s.Count)
}

// NonZeroAverage returns the running average excluding zero data points.
func (s *MetricSummary) NonZeroAverage() float64 {
	if s.NonZeroCount == 0 {
		return 0
	}
	return s.NonZeroSum / float64(s.NonZeroCount)
}

// record updates the summary with a new value. Returns true if a new peak was set.
func (s *MetricSummary) record(value float64, t time.Time, ctx string) bool {
	s.Sum += value
	s.Count++
	if value != 0 {
		s.NonZeroSum += value
		s.NonZeroCount++
	}
	if value > s.Peak {
		s.Peak = value
		s.PeakTime = t
		s.PeakCtx = ctx
		return true
	}
	return false
}

// SummarySnapshot is a read-only copy of a MetricSummary.
type SummarySnapshot struct {
	Peak    float64
	PeakCtx string
	Avg     float64 // NonZeroAverage for cost/speed, Average for others
}

// MetricsStore is the thread-safe central store for all real-time metrics.
type MetricsStore struct {
	mu sync.RWMutex

	TPS          *RingBuffer // Transactions per second (per L2 block)
	L2TxCost     *RingBuffer // Average tx cost in RBTC (per L2 block)
	L2TxSpeed    *RingBuffer // Tx send-to-receipt latency in seconds
	L2TxCount    *RingBuffer // Number of user txs per L2 block
	L1TxCount    *RingBuffer // Number of txs per L1 block
	PostingFreq  *RingBuffer // Seconds since last batcher posting
	Deposits     *RingBuffer // Number of deposits per L2 block
	Withdrawals  *RingBuffer // Number of withdrawals per L2 block

	// Per-metric peak/average summaries
	sumTPS      MetricSummary
	sumL2Cost   MetricSummary
	sumL2Speed  MetricSummary
	sumL2Count  MetricSummary
	sumL1Count  MetricSummary
	sumPostFreq MetricSummary
	sumDeposits MetricSummary
	sumWithdraw MetricSummary

	// Current traffic context (set by TUI when traffic state changes)
	trafficCtx string

	// Cumulative counters
	TotalDeposits    int64
	TotalWithdrawals int64
	TotalL2Txs       int64

	// Latest block numbers
	LatestL2Block uint64
	LatestL1Block uint64

	// Pending txs and balances
	L1PendingTxs uint64
	L2PendingTxs uint64
	L1Balance    float64 // in RBTC
	L2Balance    float64 // in RBTC

	// Status message for the TUI status bar (collector status)
	Status string

	// Action log: accumulated messages from all components
	Log *LogBuffer

	// Optional file writer for persisting log entries to disk
	logFile io.Writer

	// Optional CSV writer for stats export
	statsFile io.Writer
}

// NewMetricsStore creates a MetricsStore with the given history size for all ring buffers.
func NewMetricsStore(historySize int) *MetricsStore {
	return &MetricsStore{
		TPS:         NewRingBuffer(historySize),
		L2TxCost:    NewRingBuffer(historySize),
		L2TxSpeed:   NewRingBuffer(historySize),
		L2TxCount:   NewRingBuffer(historySize),
		L1TxCount:   NewRingBuffer(historySize),
		PostingFreq: NewRingBuffer(historySize),
		Deposits:    NewRingBuffer(historySize),
		Withdrawals: NewRingBuffer(historySize),
		Status:      "Initializing...",
		Log:         NewLogBuffer(50),
	}
}

// SetTrafficContext updates the traffic context string used to annotate peaks.
func (m *MetricsStore) SetTrafficContext(ctx string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trafficCtx = ctx
}

// addAndTrack is a helper: adds to ring buffer, updates summary, logs new peaks.
func (m *MetricsStore) addAndTrack(rb *RingBuffer, summary *MetricSummary, name string, t time.Time, value float64) {
	rb.Add(TimeValue{Time: t, Value: value})
	if summary.record(value, t, m.trafficCtx) && value > 0 {
		// New peak — log it (we're already holding the lock, so write directly)
		msg := fmt.Sprintf("[peak] %s new peak: %.4g", name, value)
		if m.trafficCtx != "" {
			msg += " (" + m.trafficCtx + ")"
		}
		m.Log.Add(LogEntry{Time: time.Now(), Message: msg})
		if m.logFile != nil {
			fmt.Fprintf(m.logFile, "%s  %s\n", time.Now().Format("2006-01-02 15:04:05.000"), msg)
		}
	}
}

// AddTPS records a TPS measurement.
func (m *MetricsStore) AddTPS(t time.Time, tps float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAndTrack(m.TPS, &m.sumTPS, "TPS", t, tps)
}

// AddL2TxCost records an average tx cost.
func (m *MetricsStore) AddL2TxCost(t time.Time, costRBTC float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAndTrack(m.L2TxCost, &m.sumL2Cost, "L2 Tx Cost", t, costRBTC)
}

// AddL2TxSpeed records a tx latency measurement.
func (m *MetricsStore) AddL2TxSpeed(t time.Time, latencySeconds float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAndTrack(m.L2TxSpeed, &m.sumL2Speed, "L2 Tx Speed", t, latencySeconds)
}

// AddL2TxCount records the number of user txs in an L2 block.
func (m *MetricsStore) AddL2TxCount(t time.Time, count float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAndTrack(m.L2TxCount, &m.sumL2Count, "Txs/L2 Block", t, count)
	m.TotalL2Txs += int64(count)
}

// AddL1TxCount records the number of txs in an L1 block.
func (m *MetricsStore) AddL1TxCount(t time.Time, count float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAndTrack(m.L1TxCount, &m.sumL1Count, "Txs/L1 Block", t, count)
}

// AddPostingFreq records seconds since last batcher posting.
func (m *MetricsStore) AddPostingFreq(t time.Time, secondsSinceLast float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAndTrack(m.PostingFreq, &m.sumPostFreq, "Posting Freq", t, secondsSinceLast)
}

// AddDeposits records the number of deposits in an L2 block.
func (m *MetricsStore) AddDeposits(t time.Time, count float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAndTrack(m.Deposits, &m.sumDeposits, "Deposits", t, count)
	m.TotalDeposits += int64(count)
}

// AddWithdrawals records the number of withdrawals in an L2 block.
func (m *MetricsStore) AddWithdrawals(t time.Time, count float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addAndTrack(m.Withdrawals, &m.sumWithdraw, "Withdrawals", t, count)
	m.TotalWithdrawals += int64(count)
}

// SetLatestBlocks updates the latest block numbers.
func (m *MetricsStore) SetLatestBlocks(l1, l2 uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l1 > 0 {
		m.LatestL1Block = l1
	}
	if l2 > 0 {
		m.LatestL2Block = l2
	}
}

// SetStatus updates the collector status message (shown in status bar).
func (m *MetricsStore) SetStatus(status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Status = status
}

// SetPendingAndBalances updates the pending tx counts and balances.
func (m *MetricsStore) SetPendingAndBalances(l1Pending, l2Pending uint64, l1Bal, l2Bal float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.L1PendingTxs = l1Pending
	m.L2PendingTxs = l2Pending
	m.L1Balance = l1Bal
	m.L2Balance = l2Bal
}

// SetLogFile sets the file writer for persisting log entries to disk.
// Must be called before any AppendLog calls (typically right after NewMetricsStore).
func (m *MetricsStore) SetLogFile(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logFile = w
}

// SetStatsFile sets the CSV file writer for stats export. Writes the CSV header.
func (m *MetricsStore) SetStatsFile(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statsFile = w
	// Write CSV header
	fmt.Fprintln(w, "timestamp,l2_block,l1_block,tps,l2_tx_cost_rbtc,l2_tx_speed_s,l2_tx_count,l1_tx_count,posting_freq_s,deposits,withdrawals,total_l2_txs,total_deposits,total_withdrawals,l1_pending_txs,l2_pending_txs,l1_balance_rbtc,l2_balance_rbtc")
}

// SetStatsFileNoHeader sets the CSV file writer without writing a header (for appending to existing files).
func (m *MetricsStore) SetStatsFileNoHeader(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statsFile = w
}

// WriteStatsRow appends a CSV row with the latest metric values.
// Called from the collector after processing a new L2 block.
func (m *MetricsStore) WriteStatsRow(t time.Time, l2Block uint64, tps, l2TxCost, l2TxSpeed, l2TxCount float64, deposits, withdrawals int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.statsFile == nil {
		return
	}

	// Get latest L1 tx count and posting freq from ring buffers
	var l1TxCount, postFreq float64
	if last, ok := m.L1TxCount.Last(); ok {
		l1TxCount = last.Value
	}
	if last, ok := m.PostingFreq.Last(); ok {
		postFreq = last.Value
	}

	fmt.Fprintf(m.statsFile, "%s,%d,%d,%.4f,%.12f,%.4f,%.0f,%.0f,%.2f,%d,%d,%d,%d,%d,%d,%d,%.8f,%.8f\n",
		t.Format("2006-01-02T15:04:05.000Z"),
		l2Block,
		m.LatestL1Block,
		tps,
		l2TxCost,
		l2TxSpeed,
		l2TxCount,
		l1TxCount,
		postFreq,
		deposits,
		withdrawals,
		m.TotalL2Txs,
		m.TotalDeposits,
		m.TotalWithdrawals,
		m.L1PendingTxs,
		m.L2PendingTxs,
		m.L1Balance,
		m.L2Balance,
	)
}

// AppendLog adds a timestamped log message to the action log and writes it to the log file.
func (m *MetricsStore) AppendLog(format string, args ...interface{}) {
	now := time.Now()
	msg := fmt.Sprintf(format, args...)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Log.Add(LogEntry{Time: now, Message: msg})
	if m.logFile != nil {
		fmt.Fprintf(m.logFile, "%s  %s\n", now.Format("2006-01-02 15:04:05.000"), msg)
	}
}

// Snapshot returns a read-only copy of all current metrics data for rendering.
type Snapshot struct {
	TPS         []TimeValue
	L2TxCost    []TimeValue
	L2TxSpeed   []TimeValue
	L2TxCount   []TimeValue
	L1TxCount   []TimeValue
	PostingFreq []TimeValue
	Deposits    []TimeValue
	Withdrawals []TimeValue

	// Per-metric summaries (peak + avg)
	SumTPS      SummarySnapshot
	SumL2Cost   SummarySnapshot
	SumL2Speed  SummarySnapshot
	SumL2Count  SummarySnapshot
	SumL1Count  SummarySnapshot
	SumPostFreq SummarySnapshot
	SumDeposits SummarySnapshot
	SumWithdraw SummarySnapshot

	TotalDeposits    int64
	TotalWithdrawals int64
	TotalL2Txs       int64

	LatestL1Block uint64
	LatestL2Block uint64

	L1PendingTxs uint64
	L2PendingTxs uint64
	L1Balance    float64
	L2Balance    float64

	Status string
	Log    []LogEntry
}

// summarySnap creates a SummarySnapshot from a MetricSummary.
// If useNonZeroAvg is true, uses the non-zero average (for cost/speed metrics
// where 0 means "no data" rather than "zero value").
func summarySnap(s *MetricSummary, useNonZeroAvg bool) SummarySnapshot {
	avg := s.Average()
	if useNonZeroAvg {
		avg = s.NonZeroAverage()
	}
	return SummarySnapshot{
		Peak:    s.Peak,
		PeakCtx: s.PeakCtx,
		Avg:     avg,
	}
}

// GetSnapshot returns a consistent snapshot of all metrics under a single read lock.
func (m *MetricsStore) GetSnapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return Snapshot{
		TPS:              m.TPS.Entries(),
		L2TxCost:         m.L2TxCost.Entries(),
		L2TxSpeed:        m.L2TxSpeed.Entries(),
		L2TxCount:        m.L2TxCount.Entries(),
		L1TxCount:        m.L1TxCount.Entries(),
		PostingFreq:      m.PostingFreq.Entries(),
		Deposits:         m.Deposits.Entries(),
		Withdrawals:      m.Withdrawals.Entries(),
		SumTPS:           summarySnap(&m.sumTPS, false),
		SumL2Cost:        summarySnap(&m.sumL2Cost, true),
		SumL2Speed:       summarySnap(&m.sumL2Speed, true),
		SumL2Count:       summarySnap(&m.sumL2Count, false),
		SumL1Count:       summarySnap(&m.sumL1Count, false),
		SumPostFreq:      summarySnap(&m.sumPostFreq, true),
		SumDeposits:      summarySnap(&m.sumDeposits, false),
		SumWithdraw:      summarySnap(&m.sumWithdraw, false),
		TotalDeposits:    m.TotalDeposits,
		TotalWithdrawals: m.TotalWithdrawals,
		TotalL2Txs:       m.TotalL2Txs,
		LatestL1Block:    m.LatestL1Block,
		LatestL2Block:    m.LatestL2Block,
		L1PendingTxs:     m.L1PendingTxs,
		L2PendingTxs:     m.L2PendingTxs,
		L1Balance:        m.L1Balance,
		L2Balance:        m.L2Balance,
		Status:           m.Status,
		Log:              m.Log.Entries(),
	}
}
