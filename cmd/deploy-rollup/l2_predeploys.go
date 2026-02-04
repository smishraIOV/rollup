package main

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// l2PredeploysB64 contains gzipped, base64-encoded L2 predeploy allocations
// This is the standard OP Stack L2 genesis state that's the same across all chains
// Generated from a working deployment - only the chain ID in config differs
//
//go:embed l2_predeploys.b64
var l2PredeploysB64 string

// GetL2PredeployAllocs returns the standard L2 predeploy allocations
// These are decompressed from the embedded data
func GetL2PredeployAllocs() (map[string]interface{}, error) {
	// Decode base64
	compressed, err := base64.StdEncoding.DecodeString(l2PredeploysB64)
	if err != nil {
		return nil, fmt.Errorf("failed to decode base64: %w", err)
	}

	// Decompress gzip
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("failed to create gzip reader: %w", err)
	}
	defer reader.Close()

	decompressed, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("failed to decompress: %w", err)
	}

	// Parse JSON
	var allocs map[string]interface{}
	if err := json.Unmarshal(decompressed, &allocs); err != nil {
		return nil, fmt.Errorf("failed to parse JSON: %w", err)
	}

	return allocs, nil
}

// WriteL2PredeployAllocs writes the L2 predeploy allocations to a file
// The output format is { "alloc": { address: account, ... } } which is what l2-allocs.json expects
func WriteL2PredeployAllocs(outputPath string) error {
	allocs, err := GetL2PredeployAllocs()
	if err != nil {
		return err
	}

	// The allocs are already in the correct format (address -> account mapping)
	// Just write them directly - the genesis generation will wrap them appropriately
	data, err := json.MarshalIndent(allocs, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal allocs: %w", err)
	}

	if err := os.WriteFile(outputPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write allocs file: %w", err)
	}

	return nil
}
