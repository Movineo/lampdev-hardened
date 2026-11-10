package branch

import (
	"fmt"

	"github.com/Movineo/forkstate/internal/engine"
)

type Comparison struct {
	FirstBranch  string
	SecondBranch string
	FirstHash    string
	SecondHash   string
	Equal        bool
	Changes      []engine.Change
}

func Compare(first, second *Branch) (Comparison, error) {
	if first == nil || second == nil {
		return Comparison{}, fmt.Errorf("branches cannot be nil")
	}

	firstState, err := first.State()
	if err != nil {
		return Comparison{}, fmt.Errorf("read first branch state: %w", err)
	}

	secondState, err := second.State()
	if err != nil {
		return Comparison{}, fmt.Errorf("read second branch state: %w", err)
	}

	changes := engine.Diff(firstState, secondState)

	return Comparison{
		FirstBranch:  first.Metadata().Name,
		SecondBranch: second.Metadata().Name,
		FirstHash:    engine.Hash(firstState),
		SecondHash:   engine.Hash(secondState),
		Equal:        len(changes) == 0,
		Changes:      changes,
	}, nil
}
