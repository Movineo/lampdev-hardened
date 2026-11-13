package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
)

const historyHashVersion byte = 1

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

// HistoryHash returns the SHA-256 hash of the ordered event history.
//
// The chain starts with a 32-byte zero value. Each event is encoded with a
// version byte, sequence, type, key, and signed value before hashing it with
// the previous chain value. Event sequences and supported event semantics are
// validated before hashing.
func HistoryHash(events []Event) (string, error) {
	previous := make([]byte, sha256.Size)

	for index, event := range events {
		expected := uint64(index) + 1
		if event.Sequence != expected {
			return "", fmt.Errorf(
				"invalid event sequence: expected %d, got %d",
				expected,
				event.Sequence,
			)
		}
		if err := ValidateEvent(event); err != nil {
			return "", fmt.Errorf("event %d is invalid: %w", event.Sequence, err)
		}

		canonical := canonicalEvent(event)
		hasher := sha256.New()
		_, _ = hasher.Write(previous)
		_, _ = hasher.Write(canonical)
		previous = hasher.Sum(nil)
	}

	return hex.EncodeToString(previous), nil
}

// VerifyHistory checks an expected ordered-history hash.
func VerifyHistory(events []Event, expected string) error {
	actual, err := HistoryHash(events)
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("history hash mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

func canonicalEvent(event Event) []byte {
	var encoded bytes.Buffer
	encoded.WriteByte(historyHashVersion)
	writeUint64(&encoded, event.Sequence)
	writeString(&encoded, event.Type)
	writeString(&encoded, event.Key)
	writeUint64(&encoded, uint64(event.Value))
	return encoded.Bytes()
}

func writeString(writer io.Writer, value string) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))

	_, _ = writer.Write(length[:])
	_, _ = writer.Write([]byte(value))
}

func writeUint64(buffer io.Writer, value uint64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	_, _ = buffer.Write(encoded[:])
}
