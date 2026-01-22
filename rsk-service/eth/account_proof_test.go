package eth

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"
)

func TestStorageKeyUnmarshalText(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []byte
	}{
		{
			name:     "zero slot",
			input:    "0x0",
			expected: []byte{0x00},
		},
		{
			name:     "single byte",
			input:    "0x01",
			expected: []byte{0x01},
		},
		{
			name:     "full 32 bytes",
			input:    "0x0000000000000000000000000000000000000000000000000000000000000001",
			expected: make([]byte, 32),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var key StorageKey
			err := key.UnmarshalText([]byte(tt.input))
			require.NoError(t, err)
			if tt.name == "full 32 bytes" {
				require.Len(t, key, 32)
				require.Equal(t, byte(1), key[31])
			}
		})
	}
}

func TestStorageKeyMarshalText(t *testing.T) {
	key := StorageKey{0x01, 0x02, 0x03}
	text, err := key.MarshalText()
	require.NoError(t, err)
	require.Equal(t, "0x010203", string(text))
}

func TestStorageKeyString(t *testing.T) {
	key := StorageKey{0xab, 0xcd}
	require.Equal(t, "0xabcd", key.String())
}

func TestAccountResultStructure(t *testing.T) {
	// Test that AccountResult can be created with expected fields
	result := &AccountResult{
		AccountProof: []hexutil.Bytes{
			hexutil.MustDecode("0x1234"),
		},
		Address:     common.HexToAddress("0xCD2a3d9F938E13CD947Ec05AbC7FE734Df8DD826"),
		Balance:     (*hexutil.Big)(big.NewInt(1000000000000000000)),
		CodeHash:    common.HexToHash("0xc5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470"),
		Nonce:       hexutil.Uint64(5),
		StorageHash: common.HexToHash("0x56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421"),
		StorageProof: []StorageProofEntry{
			{
				Key:   StorageKey{0x00},
				Value: hexutil.Big(*big.NewInt(100)),
				Proof: []hexutil.Bytes{hexutil.MustDecode("0x5678")},
			},
		},
	}

	require.Equal(t, common.HexToAddress("0xCD2a3d9F938E13CD947Ec05AbC7FE734Df8DD826"), result.Address)
	require.Equal(t, hexutil.Uint64(5), result.Nonce)
	require.Len(t, result.AccountProof, 1)
	require.Len(t, result.StorageProof, 1)
}

func TestStorageProofEntryFields(t *testing.T) {
	entry := StorageProofEntry{
		Key:   StorageKey{0x00, 0x01},
		Value: hexutil.Big(*big.NewInt(42)),
		Proof: []hexutil.Bytes{
			hexutil.MustDecode("0xaabb"),
			hexutil.MustDecode("0xccdd"),
		},
	}

	require.Equal(t, StorageKey{0x00, 0x01}, entry.Key)
	require.Equal(t, big.NewInt(42), entry.Value.ToInt())
	require.Len(t, entry.Proof, 2)
}
