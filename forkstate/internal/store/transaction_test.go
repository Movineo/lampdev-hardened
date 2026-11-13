package store

import (
	"reflect"
	"testing"

	"github.com/Movineo/forkstate/internal/engine"
)

func TestWithLogsReadsAndReplacesMultipleHistories(t *testing.T) {
	root := t.TempDir()

	first, err := OpenLog(root + "/first.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := OpenLog(root + "/second.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	if err := first.Append(engine.Event{
		Sequence: 1, Type: "set", Key: "balance", Value: 100,
	}); err != nil {
		t.Fatal(err)
	}

	if err := second.Append(engine.Event{
		Sequence: 1, Type: "set", Key: "balance", Value: 250,
	}); err != nil {
		t.Fatal(err)
	}

	replacement := []engine.Event{
		{Sequence: 1, Type: "set", Key: "balance", Value: 100},
		{Sequence: 2, Type: "add", Key: "balance", Value: 50},
	}

	err = WithLogs([]*Log{second, first}, func(tx *LogTransaction) error {
		firstEvents, err := tx.Read(first)
		if err != nil {
			return err
		}
		secondEvents, err := tx.Read(second)
		if err != nil {
			return err
		}

		if len(firstEvents) != 1 || len(secondEvents) != 1 {
			t.Fatalf("unexpected transaction histories: %v %v", firstEvents, secondEvents)
		}

		return tx.Replace(first, replacement)
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := first.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, replacement) {
		t.Fatalf("replacement = %v, want %v", got, replacement)
	}
}

func TestWithLogsRejectsDuplicatePaths(t *testing.T) {
	path := t.TempDir() + "/events.jsonl"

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

	err = WithLogs([]*Log{first, second}, func(*LogTransaction) error {
		t.Fatal("callback should not run")
		return nil
	})
	if err == nil {
		t.Fatal("expected duplicate path error")
	}
}

func TestWithLogsRejectsClosedLog(t *testing.T) {
	log, err := OpenLog(t.TempDir() + "/events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	err = WithLogs([]*Log{log}, func(*LogTransaction) error {
		t.Fatal("callback should not run")
		return nil
	})
	if err == nil {
		t.Fatal("expected closed log error")
	}
}

func TestTransactionRejectsInvalidReplacementWithoutChangingHistory(t *testing.T) {
	log, err := OpenLog(t.TempDir() + "/events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	original := engine.Event{
		Sequence: 1, Type: "set", Key: "balance", Value: 100,
	}
	if err := log.Append(original); err != nil {
		t.Fatal(err)
	}

	err = WithLogs([]*Log{log}, func(tx *LogTransaction) error {
		return tx.Replace(log, []engine.Event{
			{Sequence: 2, Type: "set", Key: "balance", Value: 200},
		})
	})
	if err == nil {
		t.Fatal("expected invalid replacement error")
	}

	got, err := log.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []engine.Event{original}) {
		t.Fatalf("history changed after rejected replacement: %v", got)
	}
}
