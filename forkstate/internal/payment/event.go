package payment

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

const SchemaVersion = 1

type EventType string

const (
	EventPaymentIntentCreated   EventType = "PaymentIntentCreated"
	EventStkPushRequested       EventType = "StkPushRequested"
	EventStkPushAccepted        EventType = "StkPushAccepted"
	EventCallbackReceived       EventType = "CallbackReceived"
	EventVerificationRequested  EventType = "VerificationRequested"
	EventVerificationResult     EventType = "VerificationResult"
	EventPaymentConfirmed       EventType = "PaymentConfirmed"
	EventPaymentFailed          EventType = "PaymentFailed"
	EventPaymentMarkedUnknown   EventType = "PaymentMarkedUnknown"
	EventReconciliationMatched  EventType = "ReconciliationMatched"
	EventReconciliationMismatch EventType = "ReconciliationMismatch"
	EventManualResolution       EventType = "ManualResolution"
)

// Event is one versioned, ordered payment fact. Payload is decoded strictly
// according to Type; event payload bytes are normalized by DecodeEvent.
type Event struct {
	SchemaVersion int             `json:"schema_version"`
	Sequence      uint64          `json:"sequence"`
	PaymentID     string          `json:"payment_id"`
	RecordedAt    time.Time       `json:"recorded_at"`
	Type          EventType       `json:"type"`
	Payload       json.RawMessage `json:"payload"`
}

type PaymentIntentCreatedData struct {
	IdempotencyKey string `json:"idempotency_key"`
	OrderReference string `json:"order_reference"`
	AmountKES      int64  `json:"amount_kes"`
	MSISDNMasked   string `json:"msisdn_masked"`
	MSISDNHash     string `json:"msisdn_hash"`
}

type StkPushRequestedData struct {
	AttemptID string `json:"attempt_id"`
}

type StkPushAcceptedData struct {
	AttemptID         string `json:"attempt_id"`
	MerchantRequestID string `json:"merchant_request_id"`
	CheckoutRequestID string `json:"checkout_request_id"`
}

type CallbackReceivedData struct {
	RawPayloadHash    string `json:"raw_payload_hash"`
	MerchantRequestID string `json:"merchant_request_id,omitempty"`
	CheckoutRequestID string `json:"checkout_request_id"`
	ResultCode        string `json:"result_code,omitempty"`
	ResultDescription string `json:"result_description,omitempty"`
	ReceiptNumber     string `json:"receipt_number,omitempty"`
	AmountKES         int64  `json:"amount_kes,omitempty"`
	MSISDNHash        string `json:"msisdn_hash,omitempty"`
	Duplicate         bool   `json:"duplicate"`
}

type VerificationRequestedData struct {
	VerificationID    string `json:"verification_id"`
	CheckoutRequestID string `json:"checkout_request_id"`
}

type Classification string

const (
	ClassificationSuccess       Classification = "success"
	ClassificationFinalFailure  Classification = "final_failure"
	ClassificationUnknownVerify Classification = "unknown_verify"
)

type VerificationResultData struct {
	VerificationID    string         `json:"verification_id"`
	CheckoutRequestID string         `json:"checkout_request_id"`
	ResultCode        string         `json:"result_code"`
	ResultDescription string         `json:"result_description,omitempty"`
	ResponseCode      string         `json:"response_code,omitempty"`
	Classification    Classification `json:"classification"`
	RuleSetVersion    string         `json:"rule_set_version"`
	ReceiptNumber     string         `json:"receipt_number,omitempty"`
	AmountKES         int64          `json:"amount_kes,omitempty"`
}

type PaymentConfirmedData struct {
	ReceiptNumber string `json:"receipt_number"`
	EvidenceRef   string `json:"evidence_ref"`
}

type PaymentFailedData struct {
	Reason string `json:"reason"`
}

type PaymentMarkedUnknownData struct {
	Reason      string `json:"reason"`
	NeedsReview bool   `json:"needs_review"`
}

type MatchStrategy string

const (
	MatchByReceipt             MatchStrategy = "receipt"
	MatchByAmountTimeReference MatchStrategy = "amount_time_reference"
)

type ReconciliationMatchedData struct {
	StatementLineID string        `json:"statement_line_id"`
	ReceiptNumber   string        `json:"receipt_number"`
	AmountKES       int64         `json:"amount_kes"`
	Strategy        MatchStrategy `json:"strategy"`
	TransactionAt   time.Time     `json:"transaction_at,omitempty"`
	SettlementDate  time.Time     `json:"settlement_date,omitempty"`
}

type ReconciliationMismatchData struct {
	StatementLineID string    `json:"statement_line_id"`
	Reason          string    `json:"reason"`
	ReceiptNumber   string    `json:"receipt_number,omitempty"`
	AmountKES       int64     `json:"amount_kes,omitempty"`
	TransactionAt   time.Time `json:"transaction_at,omitempty"`
	SettlementDate  time.Time `json:"settlement_date,omitempty"`
}

type ResolutionDecision string

const (
	ResolutionConfirm     ResolutionDecision = "confirm"
	ResolutionFail        ResolutionDecision = "fail"
	ResolutionNeedsReview ResolutionDecision = "needs_review"
)

type ManualResolutionData struct {
	Actor       string             `json:"actor"`
	Reason      string             `json:"reason"`
	Decision    ResolutionDecision `json:"decision"`
	EvidenceRef string             `json:"evidence_ref,omitempty"`
}

// NewEvent constructs and validates an event. Payload must be the concrete
// data type corresponding to eventType.
func NewEvent(
	paymentID string,
	sequence uint64,
	recordedAt time.Time,
	eventType EventType,
	payload any,
) (Event, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return Event{}, fmt.Errorf("encode %s payload: %w", eventType, err)
	}
	event := Event{
		SchemaVersion: SchemaVersion,
		Sequence:      sequence,
		PaymentID:     paymentID,
		RecordedAt:    recordedAt.UTC(),
		Type:          eventType,
		Payload:       encoded,
	}
	if err := event.Validate(); err != nil {
		return Event{}, err
	}
	return event, nil
}

// DecodeEvent strictly decodes one event record and rejects trailing JSON.
func DecodeEvent(data []byte) (Event, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var event Event
	if err := decoder.Decode(&event); err != nil {
		return Event{}, fmt.Errorf("decode payment event: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return Event{}, fmt.Errorf("payment event contains multiple JSON values")
		}
		return Event{}, fmt.Errorf("decode payment event trailing data: %w", err)
	}

	payload, err := event.decodePayload()
	if err != nil {
		return Event{}, err
	}
	canonical, err := json.Marshal(payload)
	if err != nil {
		return Event{}, fmt.Errorf("normalize payment event payload: %w", err)
	}
	event.Payload = canonical
	if err := event.Validate(); err != nil {
		return Event{}, err
	}
	return event, nil
}

func (event Event) CanonicalBytes() ([]byte, error) {
	payload, err := event.decodePayload()
	if err != nil {
		return nil, err
	}
	canonicalPayload, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode canonical %s payload: %w", event.Type, err)
	}
	event.Payload = canonicalPayload
	if err := event.Validate(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return nil, fmt.Errorf("encode canonical payment event: %w", err)
	}
	return encoded, nil
}

func (event Event) Validate() error {
	if event.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported payment event schema version %d", event.SchemaVersion)
	}
	if strings.TrimSpace(event.PaymentID) == "" {
		return fmt.Errorf("payment event ID cannot be empty")
	}
	if event.Sequence == 0 {
		return fmt.Errorf("payment event sequence must be positive")
	}
	_, offset := event.RecordedAt.Zone()
	if event.RecordedAt.IsZero() || offset != 0 {
		return fmt.Errorf("payment event recorded_at must be a non-zero UTC timestamp")
	}
	payload, err := event.decodePayload()
	if err != nil {
		return err
	}
	return validatePayload(event.Type, payload)
}

func (event Event) decodePayload() (any, error) {
	if len(event.Payload) == 0 || bytes.Equal(bytes.TrimSpace(event.Payload), []byte("null")) {
		return nil, fmt.Errorf("%s payload cannot be empty or null", event.Type)
	}
	var payload any
	switch event.Type {
	case EventPaymentIntentCreated:
		payload = &PaymentIntentCreatedData{}
	case EventStkPushRequested:
		payload = &StkPushRequestedData{}
	case EventStkPushAccepted:
		payload = &StkPushAcceptedData{}
	case EventCallbackReceived:
		payload = &CallbackReceivedData{}
	case EventVerificationRequested:
		payload = &VerificationRequestedData{}
	case EventVerificationResult:
		payload = &VerificationResultData{}
	case EventPaymentConfirmed:
		payload = &PaymentConfirmedData{}
	case EventPaymentFailed:
		payload = &PaymentFailedData{}
	case EventPaymentMarkedUnknown:
		payload = &PaymentMarkedUnknownData{}
	case EventReconciliationMatched:
		payload = &ReconciliationMatchedData{}
	case EventReconciliationMismatch:
		payload = &ReconciliationMismatchData{}
	case EventManualResolution:
		payload = &ManualResolutionData{}
	default:
		return nil, fmt.Errorf("unsupported payment event type %q", event.Type)
	}

	decoder := json.NewDecoder(bytes.NewReader(event.Payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(payload); err != nil {
		return nil, fmt.Errorf("decode %s payload: %w", event.Type, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("%s payload contains multiple JSON values", event.Type)
		}
		return nil, fmt.Errorf("decode %s payload trailing data: %w", event.Type, err)
	}
	return payload, nil
}

func validatePayload(eventType EventType, payload any) error {
	required := func(values ...string) error {
		for _, value := range values {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("%s payload has a required empty field", eventType)
			}
		}
		return nil
	}
	switch value := payload.(type) {
	case *PaymentIntentCreatedData:
		if err := required(value.IdempotencyKey, value.OrderReference, value.MSISDNMasked, value.MSISDNHash); err != nil {
			return err
		}
		if value.AmountKES <= 0 {
			return fmt.Errorf("payment amount must be positive whole KSh")
		}
		if !strings.Contains(value.MSISDNMasked, "*") {
			return fmt.Errorf("MSISDN must be masked before it is stored")
		}
		if !isSHA256Hex(value.MSISDNHash) {
			return fmt.Errorf("MSISDN hash must be a keyed SHA-256 HMAC hex string")
		}
	case *StkPushRequestedData:
		return required(value.AttemptID)
	case *StkPushAcceptedData:
		return required(value.AttemptID, value.MerchantRequestID, value.CheckoutRequestID)
	case *CallbackReceivedData:
		if err := required(value.RawPayloadHash, value.CheckoutRequestID); err != nil {
			return err
		}
		if !isSHA256Hex(value.RawPayloadHash) {
			return fmt.Errorf("callback raw payload hash must be a SHA-256 hex string")
		}
		if value.AmountKES < 0 {
			return fmt.Errorf("callback amount cannot be negative")
		}
	case *VerificationRequestedData:
		return required(value.VerificationID, value.CheckoutRequestID)
	case *VerificationResultData:
		if err := required(value.VerificationID, value.CheckoutRequestID, value.ResultCode, value.RuleSetVersion); err != nil {
			return err
		}
		if value.AmountKES < 0 {
			return fmt.Errorf("verification amount cannot be negative")
		}
		switch value.Classification {
		case ClassificationSuccess, ClassificationFinalFailure, ClassificationUnknownVerify:
		default:
			return fmt.Errorf("invalid verification classification %q", value.Classification)
		}
	case *PaymentConfirmedData:
		if err := required(value.EvidenceRef); err != nil {
			return err
		}
		return nil
	case *PaymentFailedData:
		return required(value.Reason)
	case *PaymentMarkedUnknownData:
		return required(value.Reason)
	case *ReconciliationMatchedData:
		if err := required(value.StatementLineID); err != nil {
			return err
		}
		if value.AmountKES <= 0 {
			return fmt.Errorf("matched statement amount must be positive")
		}
		switch value.Strategy {
		case MatchByReceipt, MatchByAmountTimeReference:
		default:
			return fmt.Errorf("invalid reconciliation match strategy %q", value.Strategy)
		}
	case *ReconciliationMismatchData:
		return required(value.StatementLineID, value.Reason)
	case *ManualResolutionData:
		if err := required(value.Actor, value.Reason); err != nil {
			return err
		}
		switch value.Decision {
		case ResolutionConfirm, ResolutionFail, ResolutionNeedsReview:
		default:
			return fmt.Errorf("invalid manual resolution decision %q", value.Decision)
		}
		if value.Decision == ResolutionConfirm && strings.TrimSpace(value.EvidenceRef) == "" {
			return fmt.Errorf("manual confirmation requires an evidence reference")
		}
	default:
		return fmt.Errorf("unsupported payment payload type %T", payload)
	}
	return nil
}

func isSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, character := range value {
		if !((character >= '0' && character <= '9') ||
			(character >= 'a' && character <= 'f') ||
			(character >= 'A' && character <= 'F')) {
			return false
		}
	}
	return true
}

// MaskMSISDN keeps only the last four digits for display and storage.
func MaskMSISDN(msisdn string) string {
	value := normalizeMSISDN(msisdn)
	if len(value) <= 4 {
		return strings.Repeat("*", len(value))
	}
	return strings.Repeat("*", len(value)-4) + value[len(value)-4:]
}

// HashMSISDN returns a keyed SHA-256 HMAC. The key must come from an
// operator-managed secret of at least 32 bytes and must not be stored in an
// event. Formatting characters are removed before hashing.
func HashMSISDN(msisdn string, key []byte) (string, error) {
	if len(key) < 32 {
		return "", fmt.Errorf("MSISDN HMAC key must contain at least 32 bytes")
	}
	mac := hmac.New(sha256.New, key)
	if _, err := mac.Write([]byte(normalizeMSISDN(msisdn))); err != nil {
		return "", fmt.Errorf("hash MSISDN: %w", err)
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func normalizeMSISDN(msisdn string) string {
	var digits strings.Builder
	for _, character := range msisdn {
		if character >= '0' && character <= '9' {
			digits.WriteRune(character)
		}
	}
	return digits.String()
}

func normalizeKenyanMSISDN(msisdn string) (string, error) {
	for _, character := range msisdn {
		if (character >= '0' && character <= '9') ||
			character == '+' || character == ' ' || character == '(' ||
			character == ')' || character == '-' || character == '.' {
			continue
		}
		return "", fmt.Errorf("MSISDN contains an unsupported character")
	}
	normalized := normalizeMSISDN(msisdn)
	if len(normalized) != 12 || !strings.HasPrefix(normalized, "254") {
		return "", fmt.Errorf("MSISDN must be a Kenyan 254XXXXXXXXX number")
	}
	return normalized, nil
}
