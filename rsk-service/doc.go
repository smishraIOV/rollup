// Package rskservice provides RSK (Rootstock) compatible implementations of
// the op-service interfaces, enabling OP-Stack services to work with Rootstock.
//
// # Overview
//
// Rootstock (RSK) is a Bitcoin sidechain that supports smart contracts and is
// largely compatible with Ethereum. However, there are several key differences
// that this module handles:
//
//   - Trie Structure: RSK uses a binary unified trie instead of Ethereum's hexary MPT
//   - Gas Pricing: RSK uses legacy gasPrice with minimumGasPrice (no EIP-1559)
//   - No Blob Transactions: EIP-4844 is not supported
//   - Block Headers: RSK has merged mining fields and different RLP encoding
//   - Account Proofs: Different verification due to binary trie structure
//
// # Package Structure
//
//   - eth/: RSK-specific Ethereum types, block info, and proof verification
//   - sources/: RSK-compatible RPC client bindings
//   - sources/caching/: Caching utilities for sources
//   - txmgr/: RSK transaction management helpers
//
// # Usage
//
// Replace op-service imports with rsk-service for RSK-specific functionality:
//
//	import (
//	    // Instead of op-service/eth
//	    rsketh "rsk-service/eth"
//
//	    // Instead of op-service/sources
//	    rsksources "rsk-service/sources"
//
//	    // Instead of op-service/txmgr (for RSK-specific helpers)
//	    rsktxmgr "rsk-service/txmgr"
//	)
//
// # Unchanged Packages
//
// Many op-service packages work without modification for RSK and should be
// imported directly from op-service:
//
//   - clock, retry, tasks, locks, queue
//   - cliapp, flags, cliutil
//   - metrics, log, httputil
//   - crypto, signer
//   - ioutil, jsonutil
//
// # RSK Networks
//
// Common RSK RPC endpoints:
//   - RSK Mainnet: https://public-node.rsk.co (Chain ID: 30)
//   - RSK Testnet: https://public-node.testnet.rsk.co (Chain ID: 31)
//
// # Dependencies
//
// This module depends on:
//   - gorsk: RSK-specific block, trie, and proof verification
//   - github.com/ethereum-optimism/optimism: OP-Stack core types and interfaces
//   - github.com/ethereum/go-ethereum: Standard Ethereum types
package rskservice
