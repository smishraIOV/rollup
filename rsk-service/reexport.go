// Package rskservice provides RSK-compatible implementations of op-service interfaces.
//
// This module re-exports many op-service packages that work without modification
// for RSK. For RSK-specific functionality, use the eth, sources, and txmgr
// packages from this module instead of their op-service counterparts.
//
// # RSK-Specific Packages (use these instead of op-service equivalents)
//
//   - rsk-service/eth: RSK block info, types, and proof verification
//   - rsk-service/sources: RSK-compatible RPC clients
//   - rsk-service/txmgr: RSK transaction management helpers
//
// # Re-exported Packages (same as op-service)
//
// The following op-service packages work without modification for RSK:
//   - clock, retry, tasks, locks, queue
//   - cliapp, flags, cliutil
//   - metrics, log, httputil
//   - crypto, signer
//   - ioutil, jsonutil
package rskservice

// This file provides documentation about the rsk-service module structure.
// Re-exports are done through direct imports in consuming code.
//
// Example usage:
//
//   import (
//       // RSK-specific packages
//       rsketh "rsk-service/eth"
//       rsksources "rsk-service/sources"
//       rsktxmgr "rsk-service/txmgr"
//
//       // Unchanged op-service packages (import directly)
//       "github.com/ethereum-optimism/optimism/op-service/clock"
//       "github.com/ethereum-optimism/optimism/op-service/retry"
//       "github.com/ethereum-optimism/optimism/op-service/cliapp"
//   )
