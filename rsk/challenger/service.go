package challenger

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum-optimism/optimism/op-service/cliapp"
	"github.com/ethereum-optimism/optimism/op-service/dial"
	"github.com/ethereum-optimism/optimism/op-service/httputil"
	opmetrics "github.com/ethereum-optimism/optimism/op-service/metrics"
	"github.com/ethereum-optimism/optimism/op-service/oppprof"
	"github.com/ethereum-optimism/optimism/op-service/txmgr"
	txmgrmetrics "github.com/ethereum-optimism/optimism/op-service/txmgr/metrics"
)

var ErrAlreadyStopped = errors.New("challenger already stopped")

// Service is the cliapp.Lifecycle wrapper around the challenger driver.
//
// Wiring matches op-proposer's ProposerService shape (init L1 client, txmgr,
// metrics, pprof, then driver) so behaviour, config, and shutdown semantics
// are familiar to operators of the other oprsk-* services.
type Service struct {
	log     log.Logger
	cfg     *CLIConfig
	version string

	l1     *ethclient.Client
	txmgr  txmgr.TxManager
	driver *driver

	pprof      *oppprof.Service
	metricsSrv *httputil.HTTPServer

	stopped atomic.Bool
}

// FromCLIConfig builds (but does not Start) a Service from the validated
// CLIConfig. Mirrors ProposerServiceFromCLIConfig.
func FromCLIConfig(ctx context.Context, version string, cfg *CLIConfig, l log.Logger) (*Service, error) {
	if err := cfg.Check(); err != nil {
		return nil, fmt.Errorf("invalid challenger config: %w", err)
	}
	s := &Service{log: l, cfg: cfg, version: version}
	if err := s.init(ctx); err != nil {
		// Best-effort cleanup of any partially-initialised resources.
		_ = s.Stop(ctx)
		return nil, err
	}
	return s, nil
}

func (s *Service) init(ctx context.Context) error {
	l1, err := dial.DialEthClientWithTimeout(ctx, dial.DefaultDialTimeout, s.log, s.cfg.L1EthRpc)
	if err != nil {
		return fmt.Errorf("failed to dial L1 RPC: %w", err)
	}
	s.l1 = l1

	tm, err := txmgr.NewSimpleTxManager("challenger", s.log, &txmgrmetrics.NoopTxMetrics{}, s.cfg.TxMgrConfig)
	if err != nil {
		return fmt.Errorf("failed to init txmgr: %w", err)
	}
	s.txmgr = tm

	if err := s.startMetricsServer(); err != nil {
		return fmt.Errorf("failed to start metrics server: %w", err)
	}
	if err := s.startPProf(); err != nil {
		return fmt.Errorf("failed to start pprof: %w", err)
	}

	d, err := newDriver(s.log, s.cfg, s.l1, s.txmgr)
	if err != nil {
		return err
	}
	s.driver = d
	return nil
}

func (s *Service) startMetricsServer() error {
	if !s.cfg.MetricsConfig.Enabled {
		s.log.Info("Metrics disabled")
		return nil
	}
	r := opmetrics.NewRegistry()
	srv, err := opmetrics.StartServer(r, s.cfg.MetricsConfig.ListenAddr, s.cfg.MetricsConfig.ListenPort)
	if err != nil {
		return err
	}
	s.metricsSrv = srv
	s.log.Info("Started metrics server", "addr", srv.Addr())
	return nil
}

func (s *Service) startPProf() error {
	s.pprof = oppprof.New(
		s.cfg.PprofConfig.ListenEnabled,
		s.cfg.PprofConfig.ListenAddr,
		s.cfg.PprofConfig.ListenPort,
		s.cfg.PprofConfig.ProfileType,
		s.cfg.PprofConfig.ProfileDir,
		s.cfg.PprofConfig.ProfileFilename,
	)
	return s.pprof.Start()
}

// Start begins the polling loop. The provided context bounds the loop's
// lifetime; cancelling it will trigger graceful shutdown.
func (s *Service) Start(ctx context.Context) error {
	s.log.Info("Starting Challenger", "version", s.version)
	s.driver.Start(ctx)
	return nil
}

func (s *Service) Stopped() bool {
	return s.stopped.Load()
}

func (s *Service) Stop(ctx context.Context) error {
	if s.stopped.Load() {
		return ErrAlreadyStopped
	}
	s.log.Info("Stopping Challenger")
	var result error

	if s.driver != nil {
		if err := s.driver.Stop(ctx); err != nil {
			result = errors.Join(result, fmt.Errorf("driver stop: %w", err))
		}
	}
	if s.txmgr != nil {
		s.txmgr.Close()
	}
	if s.pprof != nil {
		if err := s.pprof.Stop(ctx); err != nil {
			result = errors.Join(result, fmt.Errorf("pprof stop: %w", err))
		}
	}
	if s.metricsSrv != nil {
		if err := s.metricsSrv.Stop(ctx); err != nil {
			result = errors.Join(result, fmt.Errorf("metrics server stop: %w", err))
		}
	}
	if s.l1 != nil {
		s.l1.Close()
	}

	if result == nil {
		s.stopped.Store(true)
		s.log.Info("Challenger stopped")
	}
	return result
}

var _ cliapp.Lifecycle = (*Service)(nil)
