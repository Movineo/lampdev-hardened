package payment

import (
	"fmt"
	"sort"
	"time"
)

type Status string

const (
	StatusIntentCreated           Status = "intent_created"
	StatusPushRequested           Status = "push_requested"
	StatusPending                 Status = "pending"
	StatusVerifying               Status = "verifying"
	StatusUnknown                 Status = "unknown"
	StatusNeedsReview             Status = "needs_review"
	StatusConfirmed               Status = "confirmed"
	StatusConfirmedReceiptPending Status = "confirmed_receipt_pending"
	StatusFailed                  Status = "failed"
)

type Evidence struct {
	Reference     string
	ReceiptNumber string
	AmountKES     int64
	Source        string
}

// State is the deterministic payment aggregate reconstructed from its events.
type State struct {
	PaymentID             string
	Sequence              uint64
	LastRecordedAt        time.Time
	IdempotencyKey        string
	OrderReference        string
	AmountKES             int64
	MSISDNMasked          string
	MSISDNHash            string
	Status                Status
	AttemptID             string
	MerchantRequestID     string
	CheckoutRequestID     string
	CurrentVerificationID string
	CallbackHashes        []string
	Evidence              []Evidence
	VerifiedFailure       bool
	ManualDecision        ResolutionDecision
	ManualEvidenceRef     string
	ReceiptNumber         string
}

func (state State) Clone() State {
	clone := state
	clone.CallbackHashes = append([]string(nil), state.CallbackHashes...)
	clone.Evidence = append([]Evidence(nil), state.Evidence...)
	return clone
}

// Apply validates and applies one event without mutating the input state.
func Apply(state State, event Event, table ResultCodeTable) (State, error) {
	if err := event.Validate(); err != nil {
		return State{}, err
	}
	expectedSequence := state.Sequence + 1
	if event.Sequence != expectedSequence {
		return State{}, fmt.Errorf(
			"invalid payment event sequence: expected %d, got %d",
			expectedSequence,
			event.Sequence,
		)
	}
	if state.Sequence > 0 && event.PaymentID != state.PaymentID {
		return State{}, fmt.Errorf(
			"payment event ID mismatch: expected %q, got %q",
			state.PaymentID,
			event.PaymentID,
		)
	}
	if state.Sequence > 0 && event.RecordedAt.Before(state.LastRecordedAt) {
		return State{}, fmt.Errorf("payment event recorded_at precedes previous event")
	}

	next := state.Clone()
	if state.Sequence == 0 && event.Type != EventPaymentIntentCreated {
		return State{}, fmt.Errorf("first payment event must be %s", EventPaymentIntentCreated)
	}
	if state.Sequence > 0 && event.Type == EventPaymentIntentCreated {
		return State{}, fmt.Errorf("payment intent can only be created once")
	}

	switch event.Type {
	case EventPaymentIntentCreated:
		data, err := payloadAs[PaymentIntentCreatedData](event)
		if err != nil {
			return State{}, err
		}
		next = State{
			PaymentID:      event.PaymentID,
			IdempotencyKey: data.IdempotencyKey,
			OrderReference: data.OrderReference,
			AmountKES:      data.AmountKES,
			MSISDNMasked:   data.MSISDNMasked,
			MSISDNHash:     data.MSISDNHash,
			Status:         StatusIntentCreated,
		}

	case EventStkPushRequested:
		data, err := payloadAs[StkPushRequestedData](event)
		if err != nil {
			return State{}, err
		}
		if isFinal(state.Status) {
			return State{}, fmt.Errorf("cannot request STK push for a final payment")
		}
		if state.Status != StatusIntentCreated {
			return State{}, fmt.Errorf("STK push request is invalid in status %q", state.Status)
		}
		next.AttemptID = data.AttemptID
		next.Status = StatusPushRequested

	case EventStkPushAccepted:
		data, err := payloadAs[StkPushAcceptedData](event)
		if err != nil {
			return State{}, err
		}
		if state.Status != StatusPushRequested || data.AttemptID != state.AttemptID {
			return State{}, fmt.Errorf("STK acceptance does not match the outstanding request")
		}
		if state.CheckoutRequestID != "" && state.CheckoutRequestID != data.CheckoutRequestID {
			return State{}, fmt.Errorf("STK acceptance conflicts with the known CheckoutRequestID")
		}
		if state.MerchantRequestID != "" && state.MerchantRequestID != data.MerchantRequestID {
			return State{}, fmt.Errorf("STK acceptance conflicts with the known MerchantRequestID")
		}
		next.MerchantRequestID = data.MerchantRequestID
		next.CheckoutRequestID = data.CheckoutRequestID
		next.Status = StatusPending

	case EventCallbackReceived:
		data, err := payloadAs[CallbackReceivedData](event)
		if err != nil {
			return State{}, err
		}
		if state.Status == StatusIntentCreated || state.Status == "" || state.Status == StatusFailed {
			return State{}, fmt.Errorf("callback is invalid in status %q", state.Status)
		}
		if state.CheckoutRequestID != "" && state.CheckoutRequestID != data.CheckoutRequestID {
			return State{}, fmt.Errorf("callback CheckoutRequestID does not match payment")
		}
		if state.MerchantRequestID != "" &&
			data.MerchantRequestID != "" &&
			state.MerchantRequestID != data.MerchantRequestID {
			return State{}, fmt.Errorf("callback MerchantRequestID does not match payment")
		}
		duplicate := contains(state.CallbackHashes, data.RawPayloadHash)
		if data.Duplicate != duplicate {
			return State{}, fmt.Errorf("callback duplicate flag does not match payment history")
		}
		if state.CheckoutRequestID == "" {
			next.CheckoutRequestID = data.CheckoutRequestID
		}
		if state.MerchantRequestID == "" {
			next.MerchantRequestID = data.MerchantRequestID
		}
		if !duplicate {
			next.CallbackHashes = append(next.CallbackHashes, data.RawPayloadHash)
			sort.Strings(next.CallbackHashes)
		}
		if state.Status == StatusConfirmedReceiptPending && data.ReceiptNumber != "" {
			next.Evidence = append(next.Evidence, Evidence{
				Reference:     data.RawPayloadHash,
				ReceiptNumber: data.ReceiptNumber,
				AmountKES:     state.AmountKES,
				Source:        "callback",
			})
			next.ReceiptNumber = data.ReceiptNumber
			next.Status = StatusConfirmed
		}
		// A callback is only a hint. It never changes the payment outcome.

	case EventVerificationRequested:
		data, err := payloadAs[VerificationRequestedData](event)
		if err != nil {
			return State{}, err
		}
		if isFinal(state.Status) {
			return State{}, fmt.Errorf("cannot verify a final payment")
		}
		if state.CheckoutRequestID == "" || data.CheckoutRequestID != state.CheckoutRequestID {
			return State{}, fmt.Errorf("verification request has no matching CheckoutRequestID")
		}
		if state.Status != StatusPushRequested &&
			state.Status != StatusPending &&
			state.Status != StatusUnknown &&
			state.Status != StatusNeedsReview {
			return State{}, fmt.Errorf("verification request is invalid in status %q", state.Status)
		}
		next.CurrentVerificationID = data.VerificationID
		next.Status = StatusVerifying

	case EventVerificationResult:
		data, err := payloadAs[VerificationResultData](event)
		if err != nil {
			return State{}, err
		}
		if err := table.Validate(); err != nil {
			return State{}, err
		}
		if state.Status != StatusVerifying ||
			state.CurrentVerificationID != data.VerificationID ||
			state.CheckoutRequestID != data.CheckoutRequestID {
			return State{}, fmt.Errorf("verification result does not match the outstanding request")
		}
		if table.Version != data.RuleSetVersion {
			return State{}, fmt.Errorf(
				"verification result rule-set version mismatch: expected %q, got %q",
				table.Version,
				data.RuleSetVersion,
			)
		}
		classification := table.Classify(data.ResultCode)
		if classification != data.Classification {
			return State{}, fmt.Errorf(
				"verification result classification mismatch for code %q: configured %q, event says %q",
				data.ResultCode,
				classification,
				data.Classification,
			)
		}
		switch classification {
		case ClassificationSuccess:
			if data.AmountKES != 0 && data.AmountKES != state.AmountKES {
				return State{}, fmt.Errorf("successful verification amount differs from payment amount")
			}
			if receipt := evidenceReceipt(state.Evidence); receipt != "" && receipt != data.ReceiptNumber {
				return State{}, fmt.Errorf("verification receipt conflicts with existing payment evidence")
			}
			next.Evidence = append(next.Evidence, Evidence{
				Reference:     data.VerificationID,
				ReceiptNumber: data.ReceiptNumber,
				AmountKES:     data.AmountKES,
				Source:        "verification",
			})
			if data.ReceiptNumber == "" {
				next.Status = StatusConfirmedReceiptPending
			} else {
				next.Status = StatusPending
			}
			next.VerifiedFailure = false
		case ClassificationFinalFailure:
			next.Status = StatusPending
			next.VerifiedFailure = true
		case ClassificationUnknownVerify:
			next.Status = StatusUnknown
			next.VerifiedFailure = false
		}
		next.CurrentVerificationID = ""

	case EventPaymentConfirmed:
		data, err := payloadAs[PaymentConfirmedData](event)
		if err != nil {
			return State{}, err
		}
		if isFinal(state.Status) {
			return State{}, fmt.Errorf("payment can be confirmed at most once")
		}
		if state.ManualDecision == ResolutionFail {
			return State{}, fmt.Errorf("manual resolution marked payment as failed")
		}
		if state.ManualDecision == ResolutionConfirm && state.ManualEvidenceRef != data.EvidenceRef {
			return State{}, fmt.Errorf("payment confirmation does not match manual resolution evidence")
		}
		evidence, ok := findEvidence(state.Evidence, data.EvidenceRef)
		if !ok || evidence.ReceiptNumber != data.ReceiptNumber || evidence.AmountKES != state.AmountKES ||
			data.ReceiptNumber == "" && evidence.Source == "" {
			return State{}, fmt.Errorf("payment confirmation lacks matching verification or statement evidence")
		}
		next.Status = StatusConfirmed
		next.ReceiptNumber = data.ReceiptNumber

	case EventPaymentFailed:
		if _, err := payloadAs[PaymentFailedData](event); err != nil {
			return State{}, err
		}
		if isFinal(state.Status) {
			return State{}, fmt.Errorf("payment is already final")
		}
		if state.ManualDecision == ResolutionConfirm {
			return State{}, fmt.Errorf("manual resolution marked payment for confirmation")
		}
		if !state.VerifiedFailure && state.ManualDecision != ResolutionFail {
			return State{}, fmt.Errorf("payment failure lacks final verification or manual resolution")
		}
		next.Status = StatusFailed
		next.VerifiedFailure = false

	case EventPaymentMarkedUnknown:
		data, err := payloadAs[PaymentMarkedUnknownData](event)
		if err != nil {
			return State{}, err
		}
		if isFinal(state.Status) {
			return State{}, fmt.Errorf("cannot mark a final payment unknown")
		}
		if data.NeedsReview {
			next.Status = StatusNeedsReview
		} else {
			next.Status = StatusUnknown
		}
		next.CurrentVerificationID = ""
		next.VerifiedFailure = false

	case EventReconciliationMatched:
		data, err := payloadAs[ReconciliationMatchedData](event)
		if err != nil {
			return State{}, err
		}
		if data.AmountKES != state.AmountKES {
			return State{}, fmt.Errorf("matched statement amount does not match payment amount")
		}
		if state.Status == StatusFailed {
			return State{}, fmt.Errorf("failed payment cannot be matched as a successful payment")
		}
		if state.Status == StatusConfirmed && data.ReceiptNumber != "" && data.ReceiptNumber != state.ReceiptNumber {
			return State{}, fmt.Errorf("statement receipt conflicts with confirmed payment receipt")
		}
		if receipt := evidenceReceipt(state.Evidence); data.ReceiptNumber != "" && receipt != "" && receipt != data.ReceiptNumber {
			return State{}, fmt.Errorf("statement receipt conflicts with existing payment evidence")
		}
		if existing, ok := findEvidence(state.Evidence, data.StatementLineID); ok {
			if existing.ReceiptNumber != data.ReceiptNumber || existing.AmountKES != data.AmountKES {
				return State{}, fmt.Errorf("statement line was already recorded with different details")
			}
		} else {
			next.Evidence = append(next.Evidence, Evidence{
				Reference:     data.StatementLineID,
				ReceiptNumber: data.ReceiptNumber,
				AmountKES:     data.AmountKES,
				Source:        "statement",
			})
		}
		if state.Status == StatusConfirmedReceiptPending && data.ReceiptNumber != "" {
			next.ReceiptNumber = data.ReceiptNumber
			next.Status = StatusConfirmed
		}

	case EventReconciliationMismatch:
		if _, err := payloadAs[ReconciliationMismatchData](event); err != nil {
			return State{}, err
		}
		if !isFinal(state.Status) {
			next.Status = StatusNeedsReview
		}

	case EventManualResolution:
		data, err := payloadAs[ManualResolutionData](event)
		if err != nil {
			return State{}, err
		}
		if isFinal(state.Status) {
			return State{}, fmt.Errorf("cannot manually resolve a final payment")
		}
		switch data.Decision {
		case ResolutionConfirm:
			if _, ok := findEvidence(state.Evidence, data.EvidenceRef); !ok {
				return State{}, fmt.Errorf("manual confirmation requires existing verification or statement evidence")
			}
			next.ManualEvidenceRef = data.EvidenceRef
		case ResolutionFail:
			next.ManualEvidenceRef = ""
		case ResolutionNeedsReview:
			next.ManualEvidenceRef = ""
		}
		next.ManualDecision = data.Decision
		if data.Decision == ResolutionNeedsReview {
			next.Status = StatusNeedsReview
		}
	}

	next.PaymentID = event.PaymentID
	next.Sequence = event.Sequence
	next.LastRecordedAt = event.RecordedAt
	return next, nil
}

func Replay(paymentID string, events []Event, table ResultCodeTable) (State, error) {
	if err := table.Validate(); err != nil {
		return State{}, err
	}
	var state State
	for index, event := range events {
		if event.PaymentID != paymentID {
			return State{}, fmt.Errorf("event %d belongs to payment %q, not %q", index+1, event.PaymentID, paymentID)
		}
		next, err := Apply(state, event, table)
		if err != nil {
			return State{}, fmt.Errorf("payment event %d failed: %w", index+1, err)
		}
		state = next
	}
	if len(events) == 0 {
		return State{}, fmt.Errorf("payment %q has no events", paymentID)
	}
	return state, nil
}

func payloadAs[T any](event Event) (T, error) {
	var zero T
	payload, err := event.decodePayload()
	if err != nil {
		return zero, err
	}
	value, ok := payload.(*T)
	if !ok {
		return zero, fmt.Errorf("unexpected payload for event %s", event.Type)
	}
	return *value, nil
}

func isFinal(status Status) bool {
	return status == StatusConfirmed || status == StatusConfirmedReceiptPending || status == StatusFailed
}

func contains(values []string, value string) bool {
	for _, current := range values {
		if current == value {
			return true
		}
	}
	return false
}

func findEvidence(evidence []Evidence, reference string) (Evidence, bool) {
	for _, item := range evidence {
		if item.Reference == reference {
			return item, true
		}
	}
	return Evidence{}, false
}

func evidenceReceipt(evidence []Evidence) string {
	for _, item := range evidence {
		if item.ReceiptNumber != "" {
			return item.ReceiptNumber
		}
	}
	return ""
}
