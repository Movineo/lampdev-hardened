package engine

import "testing"

func BenchmarkReplay1K(b *testing.B) {
	benchmarkReplay(b, 1_000)
}

func BenchmarkReplay10K(b *testing.B) {
	benchmarkReplay(b, 10_000)
}

func BenchmarkReplay100K(b *testing.B) {
	benchmarkReplay(b, 100_000)
}

func benchmarkReplay(b *testing.B, count int) {
	events := make([]Event, count)
	for index := range events {
		events[index] = Event{
			Sequence: uint64(index + 1),
			Type:     "add",
			Key:      "counter",
			Value:    1,
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		state, err := Replay(State{"counter": 0}, events)
		if err != nil {
			b.Fatal(err)
		}
		if state["counter"] != int64(count) {
			b.Fatalf("counter = %d, want %d", state["counter"], count)
		}
	}
}
