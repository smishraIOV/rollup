package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/ethereum/go-ethereum/rpc"
)

func main() {
	var (
		rpcURL      string
		blockHash   string
		blockNumber uint64
		hasNumber   bool
		useRskip126 bool
	)

	flag.StringVar(&rpcURL, "rpc", "http://localhost:4444", "JSON-RPC endpoint")
	flag.StringVar(&blockHash, "block-hash", "", "block hash (0x...)")
	flag.Func("block-number", "block number (decimal)", func(value string) error {
		var parsed uint64
		_, err := fmt.Sscanf(value, "%d", &parsed)
		if err != nil {
			return err
		}
		blockNumber = parsed
		hasNumber = true
		return nil
	})
	flag.BoolVar(&useRskip126, "rskip126", true, "use RSKIP-126 hash (RSKIP-107 serialization)")
	flag.Parse()

	if blockHash == "" && !hasNumber {
		log.Fatal("provide --block-hash or --block-number")
	}

	ctx := context.Background()
	client, err := rpc.DialContext(ctx, rpcURL)
	if err != nil {
		log.Fatalf("rpc dial: %v", err)
	}
	defer client.Close()

	block, rawBlock, err := fetchBlock(ctx, client, blockHash, blockNumber, hasNumber)
	if err != nil {
		log.Fatalf("fetch block: %v", err)
	}

	debug := strings.EqualFold(os.Getenv("DEBUG"), "true")
	if debug {
		printJSON("Block JSON", rawBlock)
	}

	txs, err := fetchTransactions(ctx, client, block.Transactions)
	if err != nil {
		log.Fatalf("fetch txs: %v", err)
	}

	if debug {
		for _, tx := range txs {
			rawReceipt, err := fetchReceiptRaw(ctx, client, tx.Hash)
			if err != nil {
				log.Fatalf("fetch receipt %s: %v", tx.Hash, err)
			}
			printJSON(fmt.Sprintf("Receipt %s", tx.Hash), rawReceipt)
		}
	}

	encodedTxs := make([][]byte, 0, len(txs))
	for _, tx := range txs {
		encoded, err := encodeLegacyTx(tx)
		if err != nil {
			log.Fatalf("encode tx %s: %v", tx.Hash, err)
		}
		encodedTxs = append(encodedTxs, encoded)
	}

	ethRoot := ethTxTrieRoot(encodedTxs)
	rskRoot := rskjTxTrieRoot(encodedTxs, useRskip126)
	rskRootOrchid := rskjTxTrieRoot(encodedTxs, false)

	printComparison(block, txs, ethRoot[:], rskRoot, rskRootOrchid, useRskip126)
}

func printComparison(block rpcBlock, txs []rpcTx, ethRoot []byte, rskRoot []byte, rskRootOrchid []byte, useRskip126 bool) {
	headerRoot := mustHexToBytes(block.TransactionsRoot)
	fmt.Printf("Block: %s\n", block.Number)
	fmt.Printf("Block hash: %s\n", block.Hash)
	fmt.Printf("Header transactionsRoot: %s\n", block.TransactionsRoot)
	fmt.Println("Tx hashes:")
	for _, tx := range txs {
		fmt.Printf("- %s  type=%s  method=%s\n", tx.Hash, txTypeLabel(tx), txMethodLabel(tx))
	}
	fmt.Println()

	writer := tabwriter.NewWriter(os.Stdout, 0, 8, 2, ' ', 0)
	defer writer.Flush()

	fmt.Fprintln(writer, "Trie\tComputed Root\tMatches Header")
	fmt.Fprintf(writer, "Ethereum MPT\tx%x\t%v\n", ethRoot, bytesEqual(headerRoot, ethRoot))
	fmt.Fprintf(writer, "RSKJ binary (rskip126=%v)\tx%x\t%v\n", useRskip126, rskRoot, bytesEqual(headerRoot, rskRoot))
	fmt.Fprintf(writer, "RSKJ binary orchid\tx%x\t%v\n", rskRootOrchid, bytesEqual(headerRoot, rskRootOrchid))
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func printJSON(label string, raw json.RawMessage) {
	fmt.Printf("%s:\n", label)
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		fmt.Printf("%s\n\n", string(raw))
		return
	}
	pretty, err := json.MarshalIndent(decoded, "", "  ")
	if err != nil {
		fmt.Printf("%s\n\n", string(raw))
		return
	}
	fmt.Printf("%s\n\n", string(pretty))
}
