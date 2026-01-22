// Package eth provides RSK-specific Ethereum types and proof verification.
//
// RSK uses a binary trie (unlike Ethereum's hexary MPT) and a unified trie
// for accounts, contracts, and storage. This package provides proof verification
// that works with RSK's trie structure.
package eth

import (
	"bytes"
	"fmt"

	"gorsk/rskblocks"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"
)

// StorageKey is a marshaling utility for hex-encoded storage keys.
// Re-exported from op-service/eth for interface compatibility.
type StorageKey []byte

func (k *StorageKey) UnmarshalText(text []byte) error {
	textString := string(text)

	if len(textString)%2 != 0 {
		// add leading 0 if odd length
		if len(textString) >= 2 && textString[:2] == "0x" {
			textString = textString[:2] + "0" + textString[2:]
		} else {
			textString = "0" + textString
		}
	}

	// decode hex string
	b, err := hexutil.Decode(textString)
	if err != nil {
		return err
	}

	*k = b
	return nil
}

func (k StorageKey) MarshalText() ([]byte, error) {
	return []byte(hexutil.Encode(k)), nil
}

func (k StorageKey) String() string {
	return hexutil.Encode(k)
}

// StorageProofEntry represents a single storage proof from eth_getProof.
type StorageProofEntry struct {
	Key   StorageKey      `json:"key"`
	Value hexutil.Big     `json:"value"`
	Proof []hexutil.Bytes `json:"proof"`
}

// AccountResult represents the result of an eth_getProof call for RSK.
// The structure matches op-service/eth.AccountResult for interface compatibility.
type AccountResult struct {
	AccountProof []hexutil.Bytes `json:"accountProof"`

	Address     common.Address `json:"address"`
	Balance     *hexutil.Big   `json:"balance"`
	CodeHash    common.Hash    `json:"codeHash"`
	Nonce       hexutil.Uint64 `json:"nonce"`
	StorageHash common.Hash    `json:"storageHash"`

	// Optional
	StorageProof []StorageProofEntry `json:"storageProof,omitempty"`
}

// Verify verifies an account (and optionally storage) proof from eth_getProof RPC
// using RSK's binary trie verification.
//
// Key differences from Ethereum verification:
//   - RSK uses a binary trie instead of hexary MPT
//   - RSK uses a unified trie for accounts and storage
//   - Storage proofs verify against state root directly (not account's storageHash)
func (res *AccountResult) Verify(stateRoot common.Hash) error {
	verifier := rskblocks.NewProofVerifier()

	// Verify storage proofs first
	// In RSK, storage is in the unified trie and verifies against state root
	for i, entry := range res.StorageProof {
		// Convert proof nodes from hexutil.Bytes to [][]byte
		proofNodes := make([][]byte, len(entry.Proof))
		for j, node := range entry.Proof {
			proofNodes[j] = node
		}

		// Convert storage key to common.Hash
		var storageKey common.Hash
		copy(storageKey[32-len(entry.Key):], entry.Key)

		// Verify using RSK's binary trie verifier
		// Note: In RSK, storage proofs verify against stateRoot (unified trie)
		result, err := verifier.VerifyStorageProof(stateRoot, res.Address, storageKey, proofNodes)
		if err != nil {
			return fmt.Errorf("failed to verify storage proof %d: %w", i, err)
		}
		if !result.Valid {
			if result.Error != nil {
				return fmt.Errorf("storage proof %d invalid: %w", i, result.Error)
			}
			return fmt.Errorf("storage proof %d invalid", i)
		}

		// Verify the value matches
		expectedValue := entry.Value.ToInt()
		if expectedValue.Cmp(common.Big0) == 0 {
			// Zero value - proof should show non-existence or zero
			if result.Value != nil && len(result.Value) > 0 {
				// Decode RLP value and check if it's zero
				var provenValue []byte
				if err := rlp.DecodeBytes(result.Value, &provenValue); err == nil {
					if len(provenValue) > 0 && !bytes.Equal(provenValue, []byte{0}) {
						return fmt.Errorf("storage proof %d: expected zero value but got %x", i, provenValue)
					}
				}
			}
		} else {
			// Non-zero value - compare
			if result.Value == nil {
				return fmt.Errorf("storage proof %d: expected value %s but got nil", i, expectedValue.String())
			}
			// RLP encode expected value for comparison
			expectedEncoded, err := rlp.EncodeToBytes(expectedValue.Bytes())
			if err != nil {
				return fmt.Errorf("failed to encode expected storage value %d: %w", i, err)
			}
			if !bytes.Equal(result.Value, expectedEncoded) {
				return fmt.Errorf("storage proof %d: value mismatch, expected %x got %x", i, expectedEncoded, result.Value)
			}
		}
	}

	// Convert account proof nodes
	accountProofNodes := make([][]byte, len(res.AccountProof))
	for i, node := range res.AccountProof {
		accountProofNodes[i] = node
	}

	// Verify account proof using RSK's binary trie
	accountResult, err := verifier.VerifyAccountProof(stateRoot, res.Address, accountProofNodes)
	if err != nil {
		return fmt.Errorf("failed to verify account proof: %w", err)
	}
	if !accountResult.Valid {
		if accountResult.Error != nil {
			return fmt.Errorf("account proof invalid: %w", accountResult.Error)
		}
		return fmt.Errorf("account proof invalid")
	}

	// Verify the account values match
	// RSK account state is RLP encoded as [nonce, balance] or [nonce, balance, storageHash, codeHash]
	// depending on whether it's an EOA or contract
	if accountResult.Value != nil && len(accountResult.Value) > 0 {
		// Decode the proven account state
		var accountState []interface{}
		if err := rlp.DecodeBytes(accountResult.Value, &accountState); err != nil {
			return fmt.Errorf("failed to decode account state from proof: %w", err)
		}

		// Create expected account state for comparison
		// RSK uses [nonce, balance, storageHash, codeHash] for contracts
		// or [nonce, balance] for EOAs
		accountClaimed := []any{uint64(res.Nonce), res.Balance.ToInt().Bytes(), res.StorageHash, res.CodeHash}
		accountClaimedValue, err := rlp.EncodeToBytes(accountClaimed)
		if err != nil {
			return fmt.Errorf("failed to encode claimed account values: %w", err)
		}

		if !bytes.Equal(accountResult.Value, accountClaimedValue) {
			// Try EOA format [nonce, balance] if contract format doesn't match
			eoaClaimed := []any{uint64(res.Nonce), res.Balance.ToInt().Bytes()}
			eoaClaimedValue, err := rlp.EncodeToBytes(eoaClaimed)
			if err != nil {
				return fmt.Errorf("failed to encode EOA account values: %w", err)
			}
			if !bytes.Equal(accountResult.Value, eoaClaimedValue) {
				return fmt.Errorf("RSK RPC account proof does not match provided values:\n"+
					"  claimed (contract): %x\n"+
					"  claimed (EOA): %x\n"+
					"  proof: %x", accountClaimedValue, eoaClaimedValue, accountResult.Value)
			}
		}
	}

	return nil
}

// VerifyWithoutValueCheck verifies only the proof structure without checking values.
// This is useful when you only need to verify the proof is valid for the address/key.
func (res *AccountResult) VerifyWithoutValueCheck(stateRoot common.Hash) error {
	verifier := rskblocks.NewProofVerifier()

	// Convert account proof nodes
	accountProofNodes := make([][]byte, len(res.AccountProof))
	for i, node := range res.AccountProof {
		accountProofNodes[i] = node
	}

	// Verify account proof
	accountResult, err := verifier.VerifyAccountProof(stateRoot, res.Address, accountProofNodes)
	if err != nil {
		return fmt.Errorf("failed to verify account proof: %w", err)
	}
	if !accountResult.Valid {
		if accountResult.Error != nil {
			return fmt.Errorf("account proof invalid: %w", accountResult.Error)
		}
		return fmt.Errorf("account proof invalid")
	}

	// Verify storage proofs
	for i, entry := range res.StorageProof {
		proofNodes := make([][]byte, len(entry.Proof))
		for j, node := range entry.Proof {
			proofNodes[j] = node
		}

		var storageKey common.Hash
		copy(storageKey[32-len(entry.Key):], entry.Key)

		result, err := verifier.VerifyStorageProof(stateRoot, res.Address, storageKey, proofNodes)
		if err != nil {
			return fmt.Errorf("failed to verify storage proof %d: %w", i, err)
		}
		if !result.Valid {
			if result.Error != nil {
				return fmt.Errorf("storage proof %d invalid: %w", i, result.Error)
			}
			return fmt.Errorf("storage proof %d invalid", i)
		}
	}

	return nil
}
