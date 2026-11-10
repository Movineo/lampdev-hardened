package store

import (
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
