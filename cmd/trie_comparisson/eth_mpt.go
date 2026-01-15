package main

import (
	"log"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/ethdb/memorydb"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/ethereum/go-ethereum/triedb"
)

func ethTxTrieRoot(txs [][]byte) common.Hash {
	tdb := triedb.NewDatabase(rawdb.NewDatabase(memorydb.New()), nil)
	tr := trie.NewEmpty(tdb)

	for idx, tx := range txs {
		key, _ := rlp.EncodeToBytes(uint(idx))
		if err := tr.Update(key, tx); err != nil {
			log.Fatalf("eth trie update failed: %v", err)
		}
	}

	return tr.Hash()
}
