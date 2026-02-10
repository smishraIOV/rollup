package main

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/jurajpiar/rollup/internal/rollupstats"
)

var (
	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("205")).
			MarginBottom(1)
	configStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("241")).
			MarginBottom(1)
	resultStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("62")).
			Padding(1, 2).
			MarginTop(1)
	errorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("196")).
			Bold(true)
	runningStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("214"))
	accountStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("99")).
			MarginBottom(1)
)

const weiPerRBTC = 1e18
const logFilename = "rollup-tui.log"

type config struct {
	L1RPC      string
	L2RPC      string
	WorkDir    string
	PrivateKey string
}

func defaultConfig() config {
	c := config{
		L1RPC:      os.Getenv("L1_RPC_URL"),
		L2RPC:      os.Getenv("L2_RPC_URL"),
		WorkDir:    os.Getenv("WORKDIR"),
		PrivateKey: os.Getenv("ROLLUP_STATS_PRIVATE_KEY"),
	}
	if c.L2RPC == "" {
		c.L2RPC = "http://127.0.0.1:8545"
	}
	if c.L1RPC == "" {
		c.L1RPC = "https://public-node.testnet.rsk.co"
	}
	return c
}

type model struct {
	list     list.Model
	viewport viewport.Model
	cfg      config
	output   string
	err      string
	running  bool
	width    int
	height   int
	// Account (from private key)
	accountAddr string
	accountL1   string
	accountL2   string
}

type experimentDone struct {
	name   string
	output string
	err    error
}

type accountRefreshed struct {
	Address string
	L1      string
	L2      string
	Err     error
}

func (m model) refreshAccount() tea.Msg {
	pk := strings.TrimSpace(strings.TrimPrefix(m.cfg.PrivateKey, "0x"))
	if pk == "" {
		return accountRefreshed{Address: "(no key set)", L1: "-", L2: "-"}
	}
	key, err := crypto.HexToECDSA(pk)
	if err != nil {
		return accountRefreshed{Err: err}
	}
	addr := crypto.PubkeyToAddress(key.PublicKey)
	l1, err := ethclient.Dial(m.cfg.L1RPC)
	if err != nil {
		return accountRefreshed{Address: addr.Hex(), Err: err}
	}
	defer l1.Close()
	l2, err := ethclient.Dial(m.cfg.L2RPC)
	if err != nil {
		return accountRefreshed{Address: addr.Hex(), Err: err}
	}
	defer l2.Close()
	ctx := context.Background()
	b1, err := l1.BalanceAt(ctx, addr, nil)
	if err != nil {
		return accountRefreshed{Address: addr.Hex(), Err: err}
	}
	b2, err := l2.BalanceAt(ctx, addr, nil)
	if err != nil {
		return accountRefreshed{Address: addr.Hex(), L1: weiToRBTC(b1), Err: err}
	}
	return accountRefreshed{
		Address: addr.Hex(),
		L1:      weiToRBTC(b1),
		L2:      weiToRBTC(b2),
	}
}

// appendLog appends a timestamped entry to rollup-tui.log (in workdir or current dir).
func appendLog(workdir, title, body string) {
	dir := workdir
	if dir == "" {
		dir = "."
	}
	f, err := os.OpenFile(filepath.Join(dir, logFilename), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	ts := time.Now().Format(time.RFC3339)
	_, _ = fmt.Fprintf(f, "\n--- %s [%s] ---\n%s\n", title, ts, body)
}

func weiToRBTC(wei *big.Int) string {
	if wei == nil {
		return "0"
	}
	f := new(big.Float).SetInt(wei)
	f.Quo(f, big.NewFloat(weiPerRBTC))
	s := f.Text('f', 8)
	return s
}

func (m model) runExperiment(name string) tea.Msg {
	cfg := &rollupstats.Config{
		L1RPC:      m.cfg.L1RPC,
		L2RPC:      m.cfg.L2RPC,
		WorkDir:    m.cfg.WorkDir,
		SampleTxs:  5,
		Blocks:     200,
		PrivateKey: m.cfg.PrivateKey,
	}
	runner, err := rollupstats.NewRunner(cfg)
	if err != nil {
		return experimentDone{name: name, err: err}
	}
	defer runner.Close()
	output, err := runner.RunExperiment(name)
	return experimentDone{name: name, output: output, err: err}
}

func (m model) Init() tea.Cmd {
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.list.SetSize(msg.Width-4, msg.Height/2-6)
		m.viewport.Width = msg.Width - 4
		if msg.Height > 12 {
			m.viewport.Height = msg.Height/2 - 2
		}
		return m, nil
	case tea.KeyMsg:
		// Always allow quit, even while an experiment is running
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		}
		if m.running {
			return m, nil
		}
		switch msg.String() {
		case "b":
			// Refresh L1/L2 account balances
			return m, tea.Cmd(func() tea.Msg {
				return m.refreshAccount()
			})
		case "enter":
			i, ok := m.list.SelectedItem().(item)
			if !ok {
				return m, nil
			}
			m.running = true
			m.output = ""
			m.err = ""
			name := i.Title()
			return m, tea.Cmd(func() tea.Msg {
				return m.runExperiment(name)
			})
		case "pgup", "pgdown", "alt+up", "alt+down":
			var cmd tea.Cmd
			m.viewport, cmd = m.viewport.Update(msg)
			return m, cmd
		}
	case accountRefreshed:
		if msg.Err != nil {
			m.accountAddr = "(error)"
			m.accountL1 = "-"
			m.accountL2 = "-"
			m.output = "Account refresh: " + msg.Err.Error()
			m.viewport.SetContent(m.output)
			appendLog(m.cfg.WorkDir, "Account refresh", m.output)
		} else {
			m.accountAddr = msg.Address
			m.accountL1 = msg.L1
			m.accountL2 = msg.L2
			appendLog(m.cfg.WorkDir, "Account refresh", fmt.Sprintf("Address: %s  L1: %s RBTC  L2: %s RBTC", msg.Address, msg.L1, msg.L2))
		}
		return m, nil
	case experimentDone:
		m.running = false
		if msg.err != nil {
			m.err = msg.err.Error()
			m.output = "Error: " + m.err
		} else {
			m.output = msg.output
			m.err = ""
		}
		m.viewport.SetContent(m.output)
		m.viewport.GotoTop()
		appendLog(m.cfg.WorkDir, msg.name, m.output)
		return m, nil
	}
	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m model) View() string {
	if m.width == 0 {
		m.width = 80
	}
	cfgText := configStyle.Render(fmt.Sprintf("L1: %s  L2: %s  Workdir: %s",
		trunc(m.cfg.L1RPC, 30), trunc(m.cfg.L2RPC, 25), trunc(m.cfg.WorkDir, 25)))
	addrStr := "(press b to load)"
	if m.accountAddr != "" {
		addrStr = trunc(m.accountAddr, 18)
	}
	l1Str, l2Str := m.accountL1, m.accountL2
	if l1Str == "" {
		l1Str = "-"
	}
	if l2Str == "" {
		l2Str = "-"
	}
	accountText := accountStyle.Render(fmt.Sprintf("Account: %s  |  L1: %s RBTC  |  L2: %s RBTC  [b: refresh]",
		addrStr, l1Str, l2Str))
	title := titleStyle.Render("Rollup experiments (Enter = run, b = refresh account, PgUp/PgDn = scroll output, q = quit)")
	listView := m.list.View()

	var result string
	if m.running {
		result = resultStyle.Render(runningStyle.Render("Running... (output will appear when done; q to quit)"))
	} else {
		result = resultStyle.Render(m.viewport.View())
	}

	return lipgloss.JoinVertical(lipgloss.Left, title, cfgText, accountText, listView, result)
}

func trunc(s string, n int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(not set)"
	}
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}

type item string

func (i item) Title() string       { return string(i) }
func (i item) Description() string { return "" }
func (i item) FilterValue() string { return string(i) }

func main() {
	cfg := defaultConfig()
	items := make([]list.Item, len(rollupstats.AllExperiments))
	for i, name := range rollupstats.AllExperiments {
		items[i] = item(name)
	}
	delegate := list.NewDefaultDelegate()
	l := list.New(items, delegate, 0, 0)
	l.Title = "Experiments"
	l.SetShowStatusBar(false)

	vp := viewport.New(76, 12)
	vp.SetContent("Select an experiment and press Enter.  PgUp/PgDn to scroll output.")

	m := model{list: l, viewport: vp, cfg: cfg}
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
