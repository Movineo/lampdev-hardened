package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"sort"
)

func Hash(state State) string {
	h := sha256.New()

	keys := make([]string, 0, len(state))
	for key := range state {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	for _, key := range keys {
		writeString(h, key)

		var value [8]byte
		binary.BigEndian.PutUint64(value[:], uint64(state[key]))
		_, _ = h.Write(value[:])
	}

	return hex.EncodeToString(h.Sum(nil))
}

func writeString(h hash.Hash, value string) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))

	_, _ = h.Write(length[:])
	_, _ = h.Write([]byte(value))
}
