package engine

import "testing"

func TestHashIsDeterministic(t *testing.T) {
	a := State{
		"balance": 1000,
		"stock":   50,
	}

	b := State{
		"stock":   50,
		"balance": 1000,
	}

	if Hash(a) != Hash(b) {
		t.Fatal("identical states produced different hashes")
	}
}

func TestDifferentStatesProduceDifferentHashes(t *testing.T) {
	a := State{"balance": 1000}
	b := State{"balance": 900}

	if Hash(a) == Hash(b) {
		t.Fatal("different states produced identical hashes")
	}
}

func TestEmptyStatesHaveSameHash(t *testing.T) {
	if Hash(State{}) != Hash(nil) {
		t.Fatal("empty states should have identical hashes")
	}
}
