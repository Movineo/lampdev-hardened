package payment

import (
	"context"
	"fmt"
	"sync"
)

// Simulator is a deterministic provider double for local development and
// tests. It does not claim to model undocumented Daraja behavior.
type Simulator struct {
	mu             sync.Mutex
	nextID         uint64
	queryResponses map[string]STKQueryResponse
}

func NewSimulator() *Simulator {
	return &Simulator{queryResponses: make(map[string]STKQueryResponse)}
}

func (simulator *Simulator) RequestSTK(_ context.Context, _ STKPushRequest) (STKPushResponse, error) {
	simulator.mu.Lock()
	defer simulator.mu.Unlock()
	simulator.nextID++
	return STKPushResponse{
		MerchantRequestID: fmt.Sprintf("SIM-MERCHANT-%06d", simulator.nextID),
		CheckoutRequestID: fmt.Sprintf("SIM-CHECKOUT-%06d", simulator.nextID),
	}, nil
}

func (simulator *Simulator) QuerySTK(_ context.Context, checkoutRequestID string) (STKQueryResponse, error) {
	simulator.mu.Lock()
	defer simulator.mu.Unlock()
	response, ok := simulator.queryResponses[checkoutRequestID]
	if !ok {
		return STKQueryResponse{ResultCode: "SIM_PENDING"}, nil
	}
	return response, nil
}

func (simulator *Simulator) SetQueryResponse(checkoutRequestID string, response STKQueryResponse) error {
	if checkoutRequestID == "" {
		return fmt.Errorf("simulator CheckoutRequestID cannot be empty")
	}
	simulator.mu.Lock()
	defer simulator.mu.Unlock()
	simulator.queryResponses[checkoutRequestID] = response
	return nil
}
