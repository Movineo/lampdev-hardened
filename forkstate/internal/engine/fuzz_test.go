package engine

import "testing"

func FuzzReplay(f *testing.F) {
	f.Add(int64(10), int64(5), "balance")
	f.Add(int64(-10), int64(20), "counter")

	f.Fuzz(func(t *testing.T, first int64, second int64, key string) {
		events := []Event{
			{Sequence: 1, Type: "set", Key: key, Value: first},
			{Sequence: 2, Type: "add", Key: key, Value: second},
		}
		_, _ = Replay(State{}, events)
	})
}
