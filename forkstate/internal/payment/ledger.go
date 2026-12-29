package payment

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

const historyHashDomain = "payguard/payment-history/v1\x00"
const stateHashDomain = "payguard/payment-state/v1\x00"

// Ledger serializes appends and maintains lookup projections over payment
// event streams. Streams remain the replay input; indexes are derived state.
type Ledger struct {
	mu sync.RWMutex

	table           ResultCodeTable
	events          map[string][]Event
	states          map[string]State
	idempotencyKeys map[string]string
	orderReferences map[string]string
	checkoutIDs     map[string]string
	merchantIDs     map[string]string
	receiptNumbers  map[string]string
	statementLines  map[string]string
}

func NewLedger(table ResultCodeTable) (*Ledger, error) {
	if err := table.Validate(); err != nil {
		return nil, err
	}
	return &Ledger{
		table:           table.clone(),
		events:          make(map[string][]Event),
		states:          make(map[string]State),
		idempotencyKeys: make(map[string]string),
		orderReferences: make(map[string]string),
		checkoutIDs:     make(map[string]string),
		merchantIDs:     make(map[string]string),
		receiptNumbers:  make(map[string]string),
		statementLines:  make(map[string]string),
	}, nil
}

// CreateIntent is idempotent on IdempotencyKey. It returns created=false and
// the original state when a repeated key has identical intent data.
func (ledger *Ledger) CreateIntent(event Event) (state State, created bool, err error) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()

	if event.Type != EventPaymentIntentCreated || event.Sequence != 1 {
		return State{}, false, fmt.Errorf("create intent requires the first payment intent event")
	}
	if err := event.Validate(); err != nil {
		return State{}, false, err
	}
	data, err := payloadAs[PaymentIntentCreatedData](event)
	if err != nil {
		return State{}, false, err
	}
	if paymentID, exists := ledger.idempotencyKeys[data.IdempotencyKey]; exists {
		existing := ledger.states[paymentID]
		if !sameIntent(existing, data) {
			return State{}, false, fmt.Errorf("idempotency key %q was already used for a different payment intent", data.IdempotencyKey)
		}
		return existing.Clone(), false, nil
	}
	if paymentID, exists := ledger.orderReferences[data.OrderReference]; exists {
		prior := ledger.states[paymentID]
		if prior.Status != StatusFailed {
			return State{}, false, fmt.Errorf(
				"order %q already has a payment that is not finally failed",
				data.OrderReference,
			)
		}
	}
	if _, exists := ledger.events[event.PaymentID]; exists {
		return State{}, false, fmt.Errorf("payment %q already exists", event.PaymentID)
	}

	state, err = Apply(State{}, event, ledger.table)
	if err != nil {
		return State{}, false, err
	}
	ledger.events[event.PaymentID] = []Event{cloneEvent(event)}
	ledger.states[event.PaymentID] = state.Clone()
	ledger.idempotencyKeys[data.IdempotencyKey] = event.PaymentID
	ledger.orderReferences[data.OrderReference] = event.PaymentID
	return state.Clone(), true, nil
}

// Append persists one event in the in-memory append-only aggregate. Durable
// JSONL publication is added with the service/storage integration phase.
func (ledger *Ledger) Append(event Event) error {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	return ledger.appendLocked(event)
}

func (ledger *Ledger) appendLocked(event Event) error {
	current, exists := ledger.states[event.PaymentID]
	if !exists {
		return fmt.Errorf("payment %q does not exist", event.PaymentID)
	}
	if event.Type == EventPaymentIntentCreated {
		return fmt.Errorf("payment intent can only be created once")
	}
	if err := event.Validate(); err != nil {
		return err
	}
	if event.Sequence == current.Sequence+1 {
		switch event.Type {
		case EventStkPushAccepted:
			data, err := payloadAs[StkPushAcceptedData](event)
			if err != nil {
				return err
			}
			if current.CheckoutRequestID != "" &&
				current.CheckoutRequestID == data.CheckoutRequestID &&
				current.MerchantRequestID == data.MerchantRequestID &&
				current.AttemptID == data.AttemptID {
				return nil
			}
		case EventPaymentConfirmed:
			data, err := payloadAs[PaymentConfirmedData](event)
			if err != nil {
				return err
			}
			if current.Status == StatusConfirmed {
				if current.ReceiptNumber == data.ReceiptNumber {
					return nil
				}
				return fmt.Errorf("payment was already confirmed with a different receipt number")
			}
		}
	}
	next, err := Apply(current, event, ledger.table)
	if err != nil {
		return err
	}
	if err := ledger.validateIndexUpdates(next, event); err != nil {
		return err
	}

	if next.CheckoutRequestID != "" {
		ledger.checkoutIDs[next.CheckoutRequestID] = event.PaymentID
	}
	if next.MerchantRequestID != "" {
		ledger.merchantIDs[next.MerchantRequestID] = event.PaymentID
	}
	for _, evidence := range next.Evidence {
		if evidence.ReceiptNumber != "" {
			ledger.receiptNumbers[evidence.ReceiptNumber] = event.PaymentID
		}
		if evidence.Source == "statement" {
			ledger.statementLines[evidence.Reference] = event.PaymentID
		}
	}
	if next.ReceiptNumber != "" {
		ledger.receiptNumbers[next.ReceiptNumber] = event.PaymentID
	}

	ledger.events[event.PaymentID] = append(ledger.events[event.PaymentID], cloneEvent(event))
	ledger.states[event.PaymentID] = next.Clone()
	return nil
}

func (ledger *Ledger) validateIndexUpdates(next State, event Event) error {
	if next.CheckoutRequestID != "" {
		if paymentID, exists := ledger.checkoutIDs[next.CheckoutRequestID]; exists && paymentID != event.PaymentID {
			return fmt.Errorf("CheckoutRequestID %q is already assigned to payment %q", next.CheckoutRequestID, paymentID)
		}
	}
	if next.MerchantRequestID != "" {
		if paymentID, exists := ledger.merchantIDs[next.MerchantRequestID]; exists && paymentID != event.PaymentID {
			return fmt.Errorf("MerchantRequestID %q is already assigned to payment %q", next.MerchantRequestID, paymentID)
		}
	}
	for _, evidence := range next.Evidence {
		if paymentID, exists := ledger.receiptNumbers[evidence.ReceiptNumber]; exists && paymentID != event.PaymentID {
			return fmt.Errorf("receipt number %q is already assigned to payment %q", evidence.ReceiptNumber, paymentID)
		}
		if evidence.Source == "statement" {
			if paymentID, exists := ledger.statementLines[evidence.Reference]; exists && paymentID != event.PaymentID {
				return fmt.Errorf("statement line %q is already assigned to payment %q", evidence.Reference, paymentID)
			}
		}
	}
	if next.ReceiptNumber != "" {
		if paymentID, exists := ledger.receiptNumbers[next.ReceiptNumber]; exists && paymentID != event.PaymentID {
			return fmt.Errorf("receipt number %q is already assigned to payment %q", next.ReceiptNumber, paymentID)
		}
	}
	return nil
}

// AppendCallback sets Duplicate from the current stream under the same lock
// used to append, so concurrent repeated callbacks cannot both be first.
func (ledger *Ledger) AppendCallback(
	paymentID string,
	recordedAt time.Time,
	data CallbackReceivedData,
) (Event, error) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	state, exists := ledger.states[paymentID]
	if !exists {
		return Event{}, fmt.Errorf("payment %q does not exist", paymentID)
	}
	data.Duplicate = contains(state.CallbackHashes, data.RawPayloadHash)
	event, err := NewEvent(
		paymentID,
		state.Sequence+1,
		recordedAt,
		EventCallbackReceived,
		data,
	)
	if err != nil {
		return Event{}, err
	}
	if err := ledger.appendLocked(event); err != nil {
		return Event{}, err
	}
	return cloneEvent(event), nil
}

// AppendVerificationResult applies the currently loaded result-code table and
// records both its version and effective classification in the event.
func (ledger *Ledger) AppendVerificationResult(
	paymentID string,
	recordedAt time.Time,
	data VerificationResultData,
) (Event, error) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	state, exists := ledger.states[paymentID]
	if !exists {
		return Event{}, fmt.Errorf("payment %q does not exist", paymentID)
	}
	data.Classification = ledger.table.Classify(data.ResultCode)
	data.RuleSetVersion = ledger.table.Version
	event, err := NewEvent(
		paymentID,
		state.Sequence+1,
		recordedAt,
		EventVerificationResult,
		data,
	)
	if err != nil {
		return Event{}, err
	}
	if err := ledger.appendLocked(event); err != nil {
		return Event{}, err
	}
	return cloneEvent(event), nil
}

func (ledger *Ledger) State(paymentID string) (State, error) {
	ledger.mu.RLock()
	defer ledger.mu.RUnlock()
	state, exists := ledger.states[paymentID]
	if !exists {
		return State{}, fmt.Errorf("payment %q does not exist", paymentID)
	}
	return state.Clone(), nil
}

func (ledger *Ledger) Events(paymentID string) ([]Event, error) {
	ledger.mu.RLock()
	defer ledger.mu.RUnlock()
	events, exists := ledger.events[paymentID]
	if !exists {
		return nil, fmt.Errorf("payment %q does not exist", paymentID)
	}
	result := make([]Event, len(events))
	for index, event := range events {
		result[index] = cloneEvent(event)
	}
	return result, nil
}

func (ledger *Ledger) FindByIdempotencyKey(key string) (string, bool) {
	ledger.mu.RLock()
	defer ledger.mu.RUnlock()
	paymentID, exists := ledger.idempotencyKeys[key]
	return paymentID, exists
}

func (ledger *Ledger) FindByOrderReference(reference string) (string, bool) {
	ledger.mu.RLock()
	defer ledger.mu.RUnlock()
	paymentID, exists := ledger.orderReferences[reference]
	return paymentID, exists
}

func (ledger *Ledger) FindByCheckoutRequestID(checkoutID string) (string, bool) {
	ledger.mu.RLock()
	defer ledger.mu.RUnlock()
	paymentID, exists := ledger.checkoutIDs[checkoutID]
	return paymentID, exists
}

func (ledger *Ledger) FindByMerchantRequestID(merchantID string) (string, bool) {
	ledger.mu.RLock()
	defer ledger.mu.RUnlock()
	paymentID, exists := ledger.merchantIDs[merchantID]
	return paymentID, exists
}

func (ledger *Ledger) FindByReceiptNumber(receipt string) (string, bool) {
	ledger.mu.RLock()
	defer ledger.mu.RUnlock()
	paymentID, exists := ledger.receiptNumbers[receipt]
	return paymentID, exists
}

func HistoryHash(events []Event) (string, error) {
	previous := make([]byte, sha256.Size)
	paymentID := ""
	for index, event := range events {
		expected := uint64(index + 1)
		if event.Sequence != expected {
			return "", fmt.Errorf("invalid payment event sequence: expected %d, got %d", expected, event.Sequence)
		}
		if index == 0 {
			paymentID = event.PaymentID
		} else if event.PaymentID != paymentID {
			return "", fmt.Errorf("payment history contains events from more than one payment")
		}
		canonical, err := event.CanonicalBytes()
		if err != nil {
			return "", fmt.Errorf("payment event %d: %w", event.Sequence, err)
		}
		hasher := sha256.New()
		_, _ = hasher.Write(previous)
		_, _ = hasher.Write([]byte(historyHashDomain))
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(canonical)))
		_, _ = hasher.Write(length[:])
		_, _ = hasher.Write(canonical)
		previous = hasher.Sum(nil)
	}
	return hex.EncodeToString(previous), nil
}

func StateHash(state State) (string, error) {
	data, err := json.Marshal(state)
	if err != nil {
		return "", fmt.Errorf("encode payment state for hashing: %w", err)
	}
	hash := sha256.Sum256(append([]byte(stateHashDomain), data...))
	return hex.EncodeToString(hash[:]), nil
}

func VerifyHistory(events []Event, expected string) error {
	actual, err := HistoryHash(events)
	if err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("payment history hash mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

func sameIntent(state State, data PaymentIntentCreatedData) bool {
	return state.OrderReference == data.OrderReference &&
		state.AmountKES == data.AmountKES &&
		state.MSISDNMasked == data.MSISDNMasked &&
		state.MSISDNHash == data.MSISDNHash
}

func cloneEvent(event Event) Event {
	event.Payload = append([]byte(nil), event.Payload...)
	return event
}
