package payment

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
)

// Simulator is a deterministic provider double for local development and
// tests. It does not claim to model undocumented Daraja behavior.
type Simulator struct {
	mu             sync.Mutex
	nextID         uint64
	nextPushError  error
	querySequences map[string][]STKQueryResponse
	queryIndexes   map[string]int
}

func NewSimulator() *Simulator {
	return &Simulator{
		querySequences: make(map[string][]STKQueryResponse),
		queryIndexes:   make(map[string]int),
	}
}

func (simulator *Simulator) RequestSTK(_ context.Context, _ STKPushRequest) (STKPushResponse, error) {
	simulator.mu.Lock()
	defer simulator.mu.Unlock()
	if simulator.nextPushError != nil {
		err := simulator.nextPushError
		simulator.nextPushError = nil
		return STKPushResponse{}, err
	}
	simulator.nextID++
	return STKPushResponse{
		MerchantRequestID: fmt.Sprintf("SIM-MERCHANT-%06d", simulator.nextID),
		CheckoutRequestID: fmt.Sprintf("SIM-CHECKOUT-%06d", simulator.nextID),
	}, nil
}

func (simulator *Simulator) QuerySTK(_ context.Context, checkoutRequestID string) (STKQueryResponse, error) {
	simulator.mu.Lock()
	defer simulator.mu.Unlock()
	responses, ok := simulator.querySequences[checkoutRequestID]
	if !ok || len(responses) == 0 {
		return STKQueryResponse{ResultCode: "SIM_PENDING"}, nil
	}
	index := simulator.queryIndexes[checkoutRequestID]
	if index >= len(responses) {
		index = len(responses) - 1
	} else {
		simulator.queryIndexes[checkoutRequestID] = index + 1
	}
	return responses[index], nil
}

func (simulator *Simulator) SetQueryResponse(checkoutRequestID string, response STKQueryResponse) error {
	return simulator.SetQuerySequence(checkoutRequestID, response)
}

func (simulator *Simulator) SetQuerySequence(checkoutRequestID string, responses ...STKQueryResponse) error {
	if checkoutRequestID == "" {
		return fmt.Errorf("simulator CheckoutRequestID cannot be empty")
	}
	if len(responses) == 0 {
		return fmt.Errorf("simulator query sequence cannot be empty")
	}
	simulator.mu.Lock()
	defer simulator.mu.Unlock()
	simulator.querySequences[checkoutRequestID] = append([]STKQueryResponse(nil), responses...)
	simulator.queryIndexes[checkoutRequestID] = 0
	return nil
}

func (simulator *Simulator) SetNextPushError(err error) error {
	if err == nil {
		return fmt.Errorf("simulator push error cannot be nil")
	}
	simulator.mu.Lock()
	defer simulator.mu.Unlock()
	simulator.nextPushError = err
	return nil
}

func (simulator *Simulator) CallbackPayload(
	checkoutRequestID string,
	resultCode string,
	receiptNumber string,
	amountKES int64,
	msisdn string,
) ([]byte, error) {
	if checkoutRequestID == "" {
		return nil, fmt.Errorf("simulator CheckoutRequestID cannot be empty")
	}
	type metadataItem struct {
		Name  string `json:"Name"`
		Value any    `json:"Value"`
	}
	payload := struct {
		Body struct {
			StkCallback struct {
				CheckoutRequestID string `json:"CheckoutRequestID"`
				ResultCode        string `json:"ResultCode"`
				CallbackMetadata  *struct {
					Items []metadataItem `json:"Item"`
				} `json:"CallbackMetadata,omitempty"`
			} `json:"stkCallback"`
		} `json:"Body"`
	}{}
	payload.Body.StkCallback.CheckoutRequestID = checkoutRequestID
	payload.Body.StkCallback.ResultCode = resultCode
	if receiptNumber != "" || amountKES > 0 || msisdn != "" {
		metadata := &struct {
			Items []metadataItem `json:"Item"`
		}{}
		if receiptNumber != "" {
			metadata.Items = append(metadata.Items, metadataItem{Name: "MpesaReceiptNumber", Value: receiptNumber})
		}
		if amountKES > 0 {
			metadata.Items = append(metadata.Items, metadataItem{Name: "Amount", Value: amountKES})
		}
		if msisdn != "" {
			metadata.Items = append(metadata.Items, metadataItem{Name: "PhoneNumber", Value: msisdn})
		}
		payload.Body.StkCallback.CallbackMetadata = metadata
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode simulator callback: %w", err)
	}
	return data, nil
}

func (simulator *Simulator) DeliverCallback(inbox *CallbackInbox, payload []byte, copies int) error {
	if inbox == nil {
		return fmt.Errorf("simulator callback delivery requires an inbox")
	}
	if copies < 1 {
		return fmt.Errorf("simulator callback delivery requires at least one copy")
	}
	for range copies {
		if _, err := inbox.Persist(payload); err != nil {
			return fmt.Errorf("persist simulator callback: %w", err)
		}
	}
	return nil
}
