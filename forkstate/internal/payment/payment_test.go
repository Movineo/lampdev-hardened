package payment

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

var testTime = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

func TestDeploymentResultCodeTableIsFailClosed(t *testing.T) {
	file, err := os.Open(filepath.Join("..", "..", "config", "result-codes.json"))
	if err != nil {
		t.Fatal(err)
	}
	table, err := LoadResultCodeTable(file)
	closeErr := file.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	if table.Classify("0") != ClassificationSuccess ||
		table.Classify("1032") != ClassificationFinalFailure ||
		table.Classify("1037") != ClassificationUnknownVerify {
		t.Fatalf("deployment result-code policy is not fail-closed: %#v", table)
	}
}

func testRules() ResultCodeTable {
	return ResultCodeTable{
		SchemaVersion: 1,
		Version:       "test-rules-v1",
		Codes: map[string]ResultCodeRule{
			"PASS": {
				Classification: ClassificationSuccess,
				Verified:       true,
				Source:         "synthetic test fixture",
			},
			"FAIL": {
				Classification: ClassificationFinalFailure,
				Verified:       true,
				Source:         "synthetic test fixture",
			},
			"1037": {
				Classification: ClassificationUnknownVerify,
				Verified:       false,
				Source:         "user-provided unofficial reference pack",
			},
		},
	}
}

func newTestLedger(t *testing.T) *Ledger {
	t.Helper()
	ledger, err := NewLedger(testRules())
	if err != nil {
		t.Fatal(err)
	}
	return ledger
}

func createIntent(t *testing.T, ledger *Ledger, paymentID, key, order string) {
	t.Helper()
	event, err := NewEvent(paymentID, 1, testTime, EventPaymentIntentCreated, PaymentIntentCreatedData{
		IdempotencyKey: key,
		OrderReference: order,
		AmountKES:      1250,
		MSISDNMasked:   "******1234",
		MSISDNHash:     strings.Repeat("c", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, created, err := ledger.CreateIntent(event); err != nil || !created {
		t.Fatalf("create intent: created=%v err=%v", created, err)
	}
}

func appendEvent(t *testing.T, ledger *Ledger, paymentID string, eventType EventType, payload any) Event {
	t.Helper()
	state, err := ledger.State(paymentID)
	if err != nil {
		t.Fatal(err)
	}
	event, err := NewEvent(paymentID, state.Sequence+1, testTime, eventType, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(event); err != nil {
		t.Fatal(err)
	}
	return event
}

func startPush(t *testing.T, ledger *Ledger, paymentID, attemptID, merchantID, checkoutID string) {
	t.Helper()
	appendEvent(t, ledger, paymentID, EventStkPushRequested, StkPushRequestedData{
		AttemptID: attemptID,
	})
	appendEvent(t, ledger, paymentID, EventStkPushAccepted, StkPushAcceptedData{
		AttemptID:         attemptID,
		MerchantRequestID: merchantID,
		CheckoutRequestID: checkoutID,
	})
}

func requestVerification(t *testing.T, ledger *Ledger, paymentID, verificationID string) {
	t.Helper()
	state, err := ledger.State(paymentID)
	if err != nil {
		t.Fatal(err)
	}
	appendEvent(t, ledger, paymentID, EventVerificationRequested, VerificationRequestedData{
		VerificationID:    verificationID,
		CheckoutRequestID: state.CheckoutRequestID,
	})
}

func confirmFromVerification(t *testing.T, ledger *Ledger, paymentID, verificationID, receipt string) {
	t.Helper()
	requestVerification(t, ledger, paymentID, verificationID)
	state, err := ledger.State(paymentID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ledger.AppendVerificationResult(paymentID, testTime, VerificationResultData{
		VerificationID:    verificationID,
		CheckoutRequestID: state.CheckoutRequestID,
		ResultCode:        "PASS",
		ReceiptNumber:     receipt,
		AmountKES:         1250,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendEvent(t, ledger, paymentID, EventPaymentConfirmed, PaymentConfirmedData{
		ReceiptNumber: receipt,
		EvidenceRef:   verificationID,
	})
}

func TestCallbackAloneCannotConfirmPayment(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	startPush(t, ledger, "pay-1", "attempt-1", "merchant-1", "checkout-pay-1")
	before, err := ledger.Events("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(mustEvent(t, ledger, "pay-1", EventStkPushAccepted, StkPushAcceptedData{
		AttemptID:         "attempt-1",
		MerchantRequestID: "merchant-1",
		CheckoutRequestID: "checkout-pay-1",
	})); err != nil {
		t.Fatalf("repeated accepted CheckoutRequestID should be idempotent: %v", err)
	}
	after, err := ledger.Events("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatal("repeated STK acceptance appended a second event")
	}

	callback, err := ledger.AppendCallback("pay-1", testTime, CallbackReceivedData{
		RawPayloadHash:    strings.Repeat("a", 64),
		MerchantRequestID: "merchant-1",
		CheckoutRequestID: "checkout-pay-1",
		ResultCode:        "PASS",
		ReceiptNumber:     "callback-receipt",
		AmountKES:         1250,
	})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := payloadAs[CallbackReceivedData](callback); err != nil || data.Duplicate {
		t.Fatalf("first callback duplicate=%v err=%v", data.Duplicate, err)
	}

	if err := ledger.Append(mustEvent(t, ledger, "pay-1", EventPaymentConfirmed, PaymentConfirmedData{
		ReceiptNumber: "callback-receipt",
		EvidenceRef:   "callback-hash",
	})); err == nil {
		t.Fatal("callback alone must not confirm payment")
	}
	state, err := ledger.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusPending || state.ReceiptNumber != "" {
		t.Fatalf("callback changed payment outcome: %#v", state)
	}
}

func TestDuplicateCallbacksAreRecordedButDoNotChangeOutcome(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	startPush(t, ledger, "pay-1", "attempt-1", "merchant-1", "checkout-pay-1")
	payload := CallbackReceivedData{
		RawPayloadHash:    strings.Repeat("b", 64),
		MerchantRequestID: "merchant-1",
		CheckoutRequestID: "checkout-pay-1",
		ResultCode:        "PASS",
		ReceiptNumber:     "untrusted-receipt",
		AmountKES:         1250,
	}
	if _, err := ledger.AppendCallback("pay-1", testTime, payload); err != nil {
		t.Fatal(err)
	}
	second, err := ledger.AppendCallback("pay-1", testTime, payload)
	if err != nil {
		t.Fatal(err)
	}
	data, err := payloadAs[CallbackReceivedData](second)
	if err != nil {
		t.Fatal(err)
	}
	if !data.Duplicate {
		t.Fatal("repeated raw callback was not marked duplicate")
	}
	state, err := ledger.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusPending || state.ReceiptNumber != "" || len(state.CallbackHashes) != 1 {
		t.Fatalf("duplicate callback changed outcome: %#v", state)
	}
}

func TestConcurrentDuplicateCallbacksAreSerialized(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	startPush(t, ledger, "pay-1", "attempt-1", "merchant-1", "checkout-pay-1")

	const callbackCount = 24
	start := make(chan struct{})
	results := make(chan Event, callbackCount)
	errors := make(chan error, callbackCount)
	var wait sync.WaitGroup
	for range callbackCount {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			event, err := ledger.AppendCallback("pay-1", testTime, CallbackReceivedData{
				RawPayloadHash:    strings.Repeat("d", 64),
				MerchantRequestID: "merchant-1",
				CheckoutRequestID: "checkout-pay-1",
				ResultCode:        "PASS",
			})
			if err != nil {
				errors <- err
				return
			}
			results <- event
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}

	firstCount := 0
	duplicateCount := 0
	for event := range results {
		data, err := payloadAs[CallbackReceivedData](event)
		if err != nil {
			t.Fatal(err)
		}
		if data.Duplicate {
			duplicateCount++
		} else {
			firstCount++
		}
	}
	if firstCount != 1 || duplicateCount != callbackCount-1 {
		t.Fatalf("callbacks first=%d duplicate=%d", firstCount, duplicateCount)
	}
	state, err := ledger.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.CallbackHashes) != 1 {
		t.Fatalf("unique callback hashes = %d, want 1", len(state.CallbackHashes))
	}
}

func TestVerifiedPaymentConfirmsAtMostOnceAndReplaysDeterministically(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	startPush(t, ledger, "pay-1", "attempt-1", "merchant-1", "checkout-pay-1")
	confirmFromVerification(t, ledger, "pay-1", "verify-1", "receipt-1")

	state, err := ledger.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusConfirmed || state.ReceiptNumber != "receipt-1" {
		t.Fatalf("confirmed state = %#v", state)
	}
	if paymentID, ok := ledger.FindByReceiptNumber("receipt-1"); !ok || paymentID != "pay-1" {
		t.Fatalf("receipt lookup = %q, %v", paymentID, ok)
	}
	if err := ledger.Append(mustEvent(t, ledger, "pay-1", EventPaymentConfirmed, PaymentConfirmedData{
		ReceiptNumber: "receipt-1",
		EvidenceRef:   "verify-1",
	})); err != nil {
		t.Fatalf("repeated same-receipt confirmation should be idempotent: %v", err)
	}

	events, err := ledger.Events("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := Replay("pay-1", events, testRules())
	if err != nil {
		t.Fatal(err)
	}
	replayedHash, err := StateHash(replayed)
	if err != nil {
		t.Fatal(err)
	}
	currentHash, err := StateHash(state)
	if err != nil {
		t.Fatal(err)
	}
	historyHash, err := HistoryHash(events)
	if err != nil {
		t.Fatal(err)
	}
	replayHistoryHash, err := HistoryHash(append([]Event(nil), events...))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(replayed, state) || replayedHash != currentHash || historyHash != replayHistoryHash {
		t.Fatalf("replay mismatch: state=%#v/%#v state hashes=%s/%s history hashes=%s/%s",
			replayed, state, replayedHash, currentHash, historyHash, replayHistoryHash)
	}
}

func Test1037RemainsUnknownAndCanBecomeNeedsReview(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	startPush(t, ledger, "pay-1", "attempt-1", "merchant-1", "checkout-pay-1")
	requestVerification(t, ledger, "pay-1", "verify-1")
	event, err := ledger.AppendVerificationResult("pay-1", testTime, VerificationResultData{
		VerificationID:    "verify-1",
		CheckoutRequestID: "checkout-pay-1",
		ResultCode:        "1037",
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := payloadAs[VerificationResultData](event)
	if err != nil {
		t.Fatal(err)
	}
	if result.Classification != ClassificationUnknownVerify {
		t.Fatalf("1037 classification = %q", result.Classification)
	}
	state, err := ledger.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusUnknown {
		t.Fatalf("1037 state = %q, want unknown", state.Status)
	}
	appendEvent(t, ledger, "pay-1", EventPaymentMarkedUnknown, PaymentMarkedUnknownData{
		Reason:      "verification window elapsed",
		NeedsReview: true,
	})
	state, err = ledger.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusNeedsReview {
		t.Fatalf("final unknown state = %q, want needs_review", state.Status)
	}
}

func TestUnverifiedSuccessClassificationFailsClosed(t *testing.T) {
	table := testRules()
	table.Codes["TENTATIVE"] = ResultCodeRule{
		Classification: ClassificationSuccess,
		Verified:       false,
		Source:         "unverified fixture",
	}
	ledger, err := NewLedger(table)
	if err != nil {
		t.Fatal(err)
	}
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	startPush(t, ledger, "pay-1", "attempt-1", "merchant-1", "checkout-pay-1")
	requestVerification(t, ledger, "pay-1", "verify-1")
	event, err := ledger.AppendVerificationResult("pay-1", testTime, VerificationResultData{
		VerificationID:    "verify-1",
		CheckoutRequestID: "checkout-pay-1",
		ResultCode:        "TENTATIVE",
		ReceiptNumber:     "not-trusted",
		AmountKES:         1250,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := payloadAs[VerificationResultData](event)
	if err != nil {
		t.Fatal(err)
	}
	if result.Classification != ClassificationUnknownVerify {
		t.Fatalf("unverified code classification = %q", result.Classification)
	}
	state, err := ledger.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusUnknown || len(state.Evidence) != 0 {
		t.Fatalf("unverified success was trusted: %#v", state)
	}
}

func TestNoSecondPromptForOrderUntilPriorPaymentIsFinal(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	startPush(t, ledger, "pay-1", "attempt-1", "merchant-1", "checkout-pay-1")
	if _, _, err := ledger.CreateIntent(newIntentEvent(t, "pay-2", "key-2", "order-1")); err == nil {
		t.Fatal("second intent for pending order must fail")
	}

	requestVerification(t, ledger, "pay-1", "verify-1")
	if _, err := ledger.AppendVerificationResult("pay-1", testTime, VerificationResultData{
		VerificationID:    "verify-1",
		CheckoutRequestID: "checkout-pay-1",
		ResultCode:        "FAIL",
	}); err != nil {
		t.Fatal(err)
	}
	appendEvent(t, ledger, "pay-1", EventPaymentFailed, PaymentFailedData{
		Reason: "verified final failure",
	})
	if _, created, err := ledger.CreateIntent(newIntentEvent(t, "pay-2", "key-2", "order-1")); err != nil || !created {
		t.Fatalf("new intent after final failure: created=%v err=%v", created, err)
	}
}

func TestIdempotencyKeyReplaysSameIntentAndRejectsChangedIntent(t *testing.T) {
	ledger := newTestLedger(t)
	event := newIntentEvent(t, "pay-1", "key-1", "order-1")
	if _, created, err := ledger.CreateIntent(event); err != nil || !created {
		t.Fatalf("first intent: created=%v err=%v", created, err)
	}
	retry := newIntentEvent(t, "new-payment-id", "key-1", "order-1")
	state, created, err := ledger.CreateIntent(retry)
	if err != nil || created || state.PaymentID != "pay-1" {
		t.Fatalf("idempotent retry: state=%#v created=%v err=%v", state, created, err)
	}

	changed, err := NewEvent("other", 1, testTime, EventPaymentIntentCreated, PaymentIntentCreatedData{
		IdempotencyKey: "key-1",
		OrderReference: "order-1",
		AmountKES:      1251,
		MSISDNMasked:   "******1234",
		MSISDNHash:     strings.Repeat("c", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ledger.CreateIntent(changed); err == nil {
		t.Fatal("reusing idempotency key with changed intent must fail")
	}
}

func TestCheckoutAndReceiptIdentifiersAreUniqueAcrossPayments(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	createIntent(t, ledger, "pay-2", "key-2", "order-2")
	appendEvent(t, ledger, "pay-1", EventStkPushRequested, StkPushRequestedData{AttemptID: "attempt-1"})
	appendEvent(t, ledger, "pay-1", EventStkPushAccepted, StkPushAcceptedData{
		AttemptID: "attempt-1", MerchantRequestID: "merchant-1", CheckoutRequestID: "checkout-shared",
	})
	appendEvent(t, ledger, "pay-2", EventStkPushRequested, StkPushRequestedData{AttemptID: "attempt-2"})
	if err := ledger.Append(mustEvent(t, ledger, "pay-2", EventStkPushAccepted, StkPushAcceptedData{
		AttemptID: "attempt-2", MerchantRequestID: "merchant-2", CheckoutRequestID: "checkout-shared",
	})); err == nil {
		t.Fatal("CheckoutRequestID must not be assigned to two payments")
	}

	appendEvent(t, ledger, "pay-2", EventStkPushAccepted, StkPushAcceptedData{
		AttemptID: "attempt-2", MerchantRequestID: "merchant-2", CheckoutRequestID: "checkout-pay-2",
	})
	confirmFromVerification(t, ledger, "pay-1", "verify-1", "receipt-shared")
	requestVerification(t, ledger, "pay-2", "verify-2")
	if _, err := ledger.AppendVerificationResult("pay-2", testTime, VerificationResultData{
		VerificationID:    "verify-2",
		CheckoutRequestID: "checkout-pay-2",
		ResultCode:        "PASS",
		ReceiptNumber:     "receipt-shared",
		AmountKES:         1250,
	}); err == nil {
		t.Fatal("receipt number must not be trusted for two payments")
	}
}

func TestStatementMatchCanConfirmButAmountMismatchCannot(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	appendEvent(t, ledger, "pay-1", EventReconciliationMatched, ReconciliationMatchedData{
		StatementLineID: "line-1",
		ReceiptNumber:   "receipt-1",
		AmountKES:       1250,
		Strategy:        MatchByReceipt,
	})
	appendEvent(t, ledger, "pay-1", EventPaymentConfirmed, PaymentConfirmedData{
		ReceiptNumber: "receipt-1",
		EvidenceRef:   "line-1",
	})
	state, err := ledger.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusConfirmed {
		t.Fatalf("statement-matched payment status = %q", state.Status)
	}

	createIntent(t, ledger, "pay-2", "key-2", "order-2")
	state, err = ledger.State("pay-2")
	if err != nil {
		t.Fatal(err)
	}
	invalid, err := NewEvent("pay-2", state.Sequence+1, testTime, EventReconciliationMatched, ReconciliationMatchedData{
		StatementLineID: "line-2",
		ReceiptNumber:   "receipt-2",
		AmountKES:       1200,
		Strategy:        MatchByAmountTimeReference,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Append(invalid); err == nil {
		t.Fatal("statement line with a mismatched amount must not confirm")
	}
}

func TestManualConfirmationRequiresAndPreservesEvidence(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")

	if err := ledger.Append(mustEvent(t, ledger, "pay-1", EventManualResolution, ManualResolutionData{
		Actor:       "operator-1",
		Reason:      "reviewed manually",
		Decision:    ResolutionConfirm,
		EvidenceRef: "line-1",
	})); err == nil {
		t.Fatal("manual confirmation without evidence must fail")
	}

	appendEvent(t, ledger, "pay-1", EventReconciliationMatched, ReconciliationMatchedData{
		StatementLineID: "line-1",
		ReceiptNumber:   "receipt-1",
		AmountKES:       1250,
		Strategy:        MatchByReceipt,
	})
	appendEvent(t, ledger, "pay-1", EventManualResolution, ManualResolutionData{
		Actor:       "operator-1",
		Reason:      "matched statement reviewed",
		Decision:    ResolutionConfirm,
		EvidenceRef: "line-1",
	})
	if err := ledger.Append(mustEvent(t, ledger, "pay-1", EventPaymentConfirmed, PaymentConfirmedData{
		ReceiptNumber: "receipt-1",
		EvidenceRef:   "other-evidence",
	})); err == nil {
		t.Fatal("confirmation must use the evidence approved by manual resolution")
	}
	appendEvent(t, ledger, "pay-1", EventPaymentConfirmed, PaymentConfirmedData{
		ReceiptNumber: "receipt-1",
		EvidenceRef:   "line-1",
	})
}

func TestEventSchemaRejectsUnknownFieldsAndVersions(t *testing.T) {
	unknownField := []byte(`{"schema_version":1,"sequence":1,"payment_id":"p","recorded_at":"2026-12-29T10:00:00Z","type":"PaymentIntentCreated","payload":{"idempotency_key":"k","order_reference":"o","amount_kes":1,"msisdn_masked":"x","msisdn_hash":"h","extra":true}}`)
	if _, err := DecodeEvent(unknownField); err == nil {
		t.Fatal("unknown event payload field must fail")
	}
	unknownVersion := []byte(`{"schema_version":2,"sequence":1,"payment_id":"p","recorded_at":"2026-12-29T10:00:00Z","type":"PaymentIntentCreated","payload":{"idempotency_key":"k","order_reference":"o","amount_kes":1,"msisdn_masked":"x","msisdn_hash":"h"}}`)
	if _, err := DecodeEvent(unknownVersion); err == nil {
		t.Fatal("unknown event schema version must fail")
	}
}

func TestDecodeEventCanonicalizesPayload(t *testing.T) {
	raw := []byte(`{"schema_version":1,"sequence":1,"payment_id":"pay-1","recorded_at":"2026-12-29T10:00:00Z","type":"PaymentIntentCreated","payload": { "idempotency_key" : "key-1", "order_reference":"order-1","amount_kes":1250,"msisdn_masked":"******1234","msisdn_hash":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc" }}`)
	event, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := event.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(canonical, []byte(`"payload": {`)) {
		t.Fatal("event payload was not canonicalized")
	}
}

func TestResultCodeTableStrictLoadAndProvenance(t *testing.T) {
	input := `{"schema_version":1,"version":"test-v1","codes":{"1037":{"classification":"unknown_verify","verified":false,"source":"supplied reference"}}}`
	table, err := LoadResultCodeTable(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if table.Classify("1037") != ClassificationUnknownVerify || table.Classify("missing") != ClassificationUnknownVerify {
		t.Fatal("unverified and missing codes must fail closed")
	}
	if _, err := LoadResultCodeTable(strings.NewReader(strings.TrimSuffix(input, "}") + `,"extra":true}`)); err == nil {
		t.Fatal("unknown table fields must fail")
	}
}

func TestOfficialDarajaTableContainsOnlyPortalConfirmedCodes(t *testing.T) {
	table := OfficialDarajaResultCodeTable()
	if table.Classify("0") != ClassificationSuccess {
		t.Fatal("official ResultCode 0 must classify as success")
	}
	if table.Classify("1032") != ClassificationFinalFailure {
		t.Fatal("official ResultCode 1032 must classify as final failure")
	}
	for _, code := range []string{"1037", "1", "1001", "2001", "17", "9999"} {
		if table.Classify(code) != ClassificationUnknownVerify {
			t.Fatalf("unofficial/unlisted code %s must fail closed", code)
		}
	}
}

func TestMSISDNMaskingAndKeyedHash(t *testing.T) {
	msisdn := "+254 712 345 678"
	if got, want := MaskMSISDN(msisdn), "********5678"; got != want {
		t.Fatalf("masked MSISDN = %q, want %q", got, want)
	}
	keyOne := []byte(strings.Repeat("a", 32))
	keyTwo := []byte(strings.Repeat("b", 32))
	first, err := HashMSISDN(msisdn, keyOne)
	if err != nil {
		t.Fatal(err)
	}
	equivalentFormat, err := HashMSISDN("254712345678", keyOne)
	if err != nil {
		t.Fatal(err)
	}
	second, err := HashMSISDN(msisdn, keyTwo)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || len(first) != 64 || first != equivalentFormat {
		t.Fatal("MSISDN HMAC must be 64 hex characters and key-dependent")
	}
	if _, err := HashMSISDN(msisdn, nil); err == nil {
		t.Fatal("short HMAC key must fail")
	}
}

func TestReplayRejectsEventMutationAndHistorySequenceGaps(t *testing.T) {
	ledger := newTestLedger(t)
	createIntent(t, ledger, "pay-1", "key-1", "order-1")
	events, err := ledger.Events("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(events[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded Event
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	decoded.Sequence = 3
	if _, err := HistoryHash([]Event{decoded}); err == nil {
		t.Fatal("history hash must reject sequence gaps")
	}
	events[0].Payload = []byte(`{"idempotency_key":"changed"}`)
	if _, err := Replay("pay-1", events, testRules()); err == nil {
		t.Fatal("replay must reject mutated invalid event data")
	}
}

func newIntentEvent(t *testing.T, paymentID, key, order string) Event {
	t.Helper()
	event, err := NewEvent(paymentID, 1, testTime, EventPaymentIntentCreated, PaymentIntentCreatedData{
		IdempotencyKey: key,
		OrderReference: order,
		AmountKES:      1250,
		MSISDNMasked:   "******1234",
		MSISDNHash:     strings.Repeat("c", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func mustEvent(t *testing.T, ledger *Ledger, paymentID string, eventType EventType, payload any) Event {
	t.Helper()
	state, err := ledger.State(paymentID)
	if err != nil {
		t.Fatal(err)
	}
	event, err := NewEvent(paymentID, state.Sequence+1, testTime, eventType, payload)
	if err != nil {
		t.Fatal(err)
	}
	return event
}
