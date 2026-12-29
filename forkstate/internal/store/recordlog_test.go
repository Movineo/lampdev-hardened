package store

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func testRecordHasher(records [][]byte) (string, error) {
	previous := make([]byte, sha256.Size)
	for _, record := range records {
		hasher := sha256.New()
		_, _ = hasher.Write(previous)
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(record)))
		_, _ = hasher.Write(length[:])
		_, _ = hasher.Write(record)
		previous = hasher.Sum(nil)
	}
	return hex.EncodeToString(previous), nil
}

func TestRecordLogAppendReopenAndVerify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "payment", "events.jsonl")
	log, err := OpenRecordLog(path, testRecordHasher)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range [][]byte{
		[]byte(`{"sequence":1,"type":"PaymentIntentCreated"}`),
		[]byte(`{"sequence":2,"type":"StkPushRequested"}`),
	} {
		if err := log.Append(record); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.VerifyHistory(); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenRecordLog(path, testRecordHasher)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	records, err := reopened.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	want := [][]byte{
		[]byte(`{"sequence":1,"type":"PaymentIntentCreated"}`),
		[]byte(`{"sequence":2,"type":"StkPushRequested"}`),
	}
	if !reflect.DeepEqual(records, want) {
		t.Fatalf("records = %q, want %q", records, want)
	}
}

func TestRecordLogRecoversIncompleteTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := OpenRecordLog(path, testRecordHasher)
	if err != nil {
		t.Fatal(err)
	}
	first := []byte(`{"sequence":1}`)
	if err := log.Append(first); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte(`{"sequence":2`)); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenRecordLog(path, testRecordHasher)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	records, err := reopened.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(records, [][]byte{first}) {
		t.Fatalf("recovered records = %q", records)
	}
}

func TestRecordLogDetectsTamperingAndRejectsMultilineRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := OpenRecordLog(path, testRecordHasher)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append([]byte(`{"sequence":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := log.Append([]byte("{\"sequence\":2}\n")); err == nil {
		t.Fatal("multiline record must fail")
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("{\"sequence\":9}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenRecordLog(path, testRecordHasher)
	if err == nil {
		_ = reopened.Close()
		t.Fatal("tampered record history must fail to open")
	}
}
