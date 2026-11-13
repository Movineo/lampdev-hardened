package store

import (
	"bytes"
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

func TestPersistsAndVerifiesHistoryHash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(engine.Event{Sequence: 1, Type: "set", Key: "value", Value: 1}); err != nil {
		t.Fatal(err)
	}
	if err := log.VerifyHistory(); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path + ".sha256")
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 65 {
		t.Fatalf("history sidecar length = %d, want 65", len(data))
	}
}

func TestHistoryVerificationDetectsTampering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(engine.Event{Sequence: 1, Type: "set", Key: "value", Value: 1}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(data, []byte(`"value":1`), []byte(`"value":2`), 1)
	if err := os.WriteFile(path, tampered, 0644); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.VerifyHistory(); err == nil {
		t.Fatal("expected tampered history verification to fail")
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

func TestRejectsUnknownEventFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	if err := os.WriteFile(path, []byte(
		`{"sequence":1,"type":"set","key":"balance","value":100,"extra":true}`+"\n",
	), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := OpenLog(path)
	if err == nil {
		t.Fatal("expected unknown event field to be rejected")
	}
}

func TestSymlinkAliasesShareCanonicalLock(t *testing.T) {
	root := t.TempDir()
	realDirectory := filepath.Join(root, "real")
	aliasDirectory := filepath.Join(root, "alias")
	if err := os.Mkdir(realDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDirectory, aliasDirectory); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	first, err := OpenLog(filepath.Join(realDirectory, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := OpenLog(filepath.Join(aliasDirectory, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	if first.path != second.path {
		t.Fatalf("canonical paths differ: %q and %q", first.path, second.path)
	}

	if err := first.Append(engine.Event{Sequence: 1, Type: "set", Key: "balance", Value: 100}); err != nil {
		t.Fatal(err)
	}
	if err := second.Append(engine.Event{Sequence: 2, Type: "add", Key: "balance", Value: 50}); err != nil {
		t.Fatal(err)
	}

	events, err := first.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("expected two events through aliased handles, got %d", len(events))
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

func TestOpenHandlesObserveAtomicEventLogReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	first, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	original := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    100,
	}
	if err := first.Append(original); err != nil {
		t.Fatal(err)
	}

	replacement := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    250,
	}

	if err := first.ReplaceEvents([]engine.Event{replacement}); err != nil {
		t.Fatalf("replace events: %v", err)
	}

	for name, log := range map[string]*Log{
		"first handle":  first,
		"second handle": second,
	} {
		events, err := log.ReadEvents()
		if err != nil {
			t.Fatalf("%s: read replacement: %v", name, err)
		}

		if !reflect.DeepEqual(events, []engine.Event{replacement}) {
			t.Fatalf(
				"%s observed %v; want replacement %v",
				name,
				events,
				replacement,
			)
		}
	}
}

func TestReplaceEventsWithEmptyHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	initial := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    100,
	}
	if err := log.Append(initial); err != nil {
		t.Fatal(err)
	}

	if err := log.ReplaceEvents(nil); err != nil {
		t.Fatalf("replace with empty history: %v", err)
	}

	events, err := log.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("expected empty history, got %v", events)
	}

	next := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    200,
	}
	if err := log.Append(next); err != nil {
		t.Fatalf("append after empty replacement: %v", err)
	}

	events, err = log.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []engine.Event{next}) {
		t.Fatalf("unexpected history after append: %v", events)
	}
}

func TestReplaceEventsRejectsInvalidSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")

	log, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	original := engine.Event{
		Sequence: 1,
		Type:     "set",
		Key:      "balance",
		Value:    100,
	}
	if err := log.Append(original); err != nil {
		t.Fatal(err)
	}

	invalid := engine.Event{
		Sequence: 2,
		Type:     "set",
		Key:      "balance",
		Value:    250,
	}

	if err := log.ReplaceEvents([]engine.Event{invalid}); err == nil {
		t.Fatal("expected invalid sequence error")
	}

	events, err := log.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []engine.Event{original}) {
		t.Fatalf("invalid replacement changed history: %v", events)
	}
}
