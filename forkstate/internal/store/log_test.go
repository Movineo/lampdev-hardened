package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Movineo/forkstate/internal/engine"
)

func TestAppendAndReopenLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history", "events.jsonl")

	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}

	events := []engine.Event{
		{Sequence: 1, Type: "set", Key: "balance", Value: 100},
		{Sequence: 2, Type: "add", Key: "balance", Value: 50},
	}

	for _, event := range events {
		if err := log.Append(event); err != nil {
			t.Fatal(err)
		}
	}

	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	if !reflect.DeepEqual(reopened.Events(), events) {
		t.Fatalf("recovered events differ: got %v, want %v", reopened.Events(), events)
	}
}

func TestRejectsInvalidSequence(t *testing.T) {
	log, err := OpenLog(filepath.Join(t.TempDir(), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	err = log.Append(engine.Event{
		Sequence: 2,
		Type:     "set",
		Key:      "balance",
		Value:    100,
	})

	if err == nil {
		t.Fatal("expected invalid sequence error")
	}
}

func TestRejectsCorruptedLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	if err := os.WriteFile(path, []byte("this is not valid JSON\n"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := OpenLog(path)
	if err == nil {
		t.Fatal("expected corrupted log error")
	}
}

func TestAppendContinuesExistingSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}

	first := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    100,
	}

	if err := log.Append(first); err != nil {
		t.Fatal(err)
	}
	log.Close()

	reopened, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	second := engine.Event{
		Sequence: 2,
		Type:     "add",
		Key:      "balance",
		Value:    50,
	}

	if err := reopened.Append(second); err != nil {
		t.Fatal(err)
	}

	if len(reopened.Events()) != 2 {
		t.Fatalf("expected 2 events, got %d", len(reopened.Events()))
	}
}

func TestRecoversIncompleteTrailingRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	first := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    100,
	}
	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}

	partial := []byte(`{"Sequence":2,"Type":"add","Key":"balance"`)
	data := append(append(append([]byte(nil), encoded...), '\n'), partial...)

	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}

	log, err := OpenLog(path)
	if err != nil {
		t.Fatalf("expected recovery to succeed: %v", err)
	}
	defer log.Close()

	events := log.Events()
	if !reflect.DeepEqual(events, []engine.Event{first}) {
		t.Fatalf("recovered events = %v, want [%v]", events, first)
	}

	recoveredData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	expectedData := append(append([]byte(nil), encoded...), '\n')
	if !reflect.DeepEqual(recoveredData, expectedData) {
		t.Fatalf("recovered file = %q, want %q", recoveredData, expectedData)
	}
}

func TestRecoveryContinuesSequenceAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	first := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    100,
	}
	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}

	data := append(append([]byte(nil), encoded...), '\n')
	data = append(data, []byte(`{"Sequence":2,"Type":"add"`)...)

	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}

	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}

	second := engine.Event{
		Sequence: 2,
		Type:     "add",
		Key:      "balance",
		Value:    50,
	}
	if err := log.Append(second); err != nil {
		t.Fatalf("append after recovery: %v", err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	want := []engine.Event{first, second}
	if !reflect.DeepEqual(reopened.Events(), want) {
		t.Fatalf("events = %v, want %v", reopened.Events(), want)
	}
}

func TestRejectsCorruptionBeforeTrailingRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	data := []byte(
		`{"Sequence":1,"Type":"set","Key":"balance","Value":100}` + "\n" +
			`not valid JSON` + "\n" +
			`{"Sequence":3`,
	)

	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}

	_, err := OpenLog(path)
	if err == nil {
		t.Fatal("expected corruption in a complete record to be rejected")
	}
}

func TestDiscardsValidJSONWithoutTrailingNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	first := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    100,
	}
	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, encoded, 0644); err != nil {
		t.Fatal(err)
	}

	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	if got := log.Events(); len(got) != 0 {
		t.Fatalf("expected incomplete record to be discarded, got %v", got)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("expected recovered file size 0, got %d", info.Size())
	}
}

func TestRecoversPartialWriteFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}

	first := engine.Event{Sequence: 1, Type: "set", Key: "balance", Value: 100}
	if err := log.Append(first); err != nil {
		t.Fatal(err)
	}

	log.writeFn = func(data []byte) (int, error) {
		n, err := log.file.Write(data[:8])
		if err != nil {
			return n, err
		}
		return n, errors.New("injected partial write failure")
	}

	second := engine.Event{Sequence: 2, Type: "add", Key: "balance", Value: 50}
	if err := log.Append(second); err == nil {
		t.Fatal("expected partial write failure")
	}

	if err := log.Append(second); err == nil {
		t.Fatal("expected failed log to reject another append")
	}

	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenLog(path)
	if err != nil {
		t.Fatalf("reopen after partial write: %v", err)
	}
	defer reopened.Close()

	if got := reopened.Events(); !reflect.DeepEqual(got, []engine.Event{first}) {
		t.Fatalf("recovered events = %v, want [%v]", got, first)
	}
}

func TestSyncFailureCanLeaveCompleteRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}

	first := engine.Event{Sequence: 1, Type: "set", Key: "balance", Value: 100}
	if err := log.Append(first); err != nil {
		t.Fatal(err)
	}

	log.syncFn = func() error {
		return errors.New("injected sync failure")
	}

	second := engine.Event{Sequence: 2, Type: "add", Key: "balance", Value: 50}
	if err := log.Append(second); err == nil {
		t.Fatal("expected sync failure")
	}

	if got := log.Events(); !reflect.DeepEqual(got, []engine.Event{first}) {
		t.Fatalf("cached events = %v, want only [%v]", got, first)
	}

	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenLog(path)
	if err != nil {
		t.Fatalf("reopen after sync failure: %v", err)
	}
	defer reopened.Close()

	want := []engine.Event{first, second}
	if got := reopened.Events(); !reflect.DeepEqual(got, want) {
		t.Fatalf("recovered events = %v, want %v", got, want)
	}
}
