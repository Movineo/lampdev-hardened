package payment

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPaymentServicePersistsIntentBeforePushAndConfirmsOnlyAfterQuery(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	simulator := NewSimulator()
	service := PaymentService{
		Repository:    repository,
		Provider:      simulator,
		MSISDNHMACKey: []byte(strings.Repeat("s", 32)),
		CallbackURL:   "https://merchant.example/webhooks/stk/deployment-token",
		Now:           func() time.Time { return testTime },
	}
	request := CreatePaymentRequest{
		IdempotencyKey: "client-key-1",
		OrderReference: "order-service-1",
		AmountKES:      1250,
		MSISDN:         "+254 712 345 678",
	}
	state, err := service.CreatePayment(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusPending || state.CheckoutRequestID == "" {
		t.Fatalf("created payment state = %#v", state)
	}
	events, err := repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if events[0].Type != EventPaymentIntentCreated || events[1].Type != EventStkPushRequested {
		t.Fatalf("provider request ordering = %q, %q", events[0].Type, events[1].Type)
	}
	for _, event := range events {
		if strings.Contains(string(event.Payload), "254712345678") {
			t.Fatal("raw MSISDN was stored in event payload")
		}
	}

	retried, err := service.CreatePayment(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if retried.PaymentID != state.PaymentID || retried.CheckoutRequestID != state.CheckoutRequestID {
		t.Fatalf("idempotent retry created a different payment: %#v", retried)
	}
	events, err = repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("event count after idempotent retry = %d, want 3", len(events))
	}

	if err := simulator.SetQueryResponse(state.CheckoutRequestID, STKQueryResponse{
		ResultCode:    "PASS",
		ReceiptNumber: "RCP-VERIFIED",
		AmountKES:     1250,
	}); err != nil {
		t.Fatal(err)
	}
	verified, err := service.Verify(context.Background(), state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Status != StatusConfirmed || verified.ReceiptNumber != "RCP-VERIFIED" {
		t.Fatalf("verified payment state = %#v", verified)
	}
}

func TestPaymentServiceRequestFailureRemainsUnknownWithoutRetryingSTK(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	service := PaymentService{
		Repository:    repository,
		Provider:      failingProvider{err: errors.New("network timeout")},
		MSISDNHMACKey: []byte(strings.Repeat("f", 32)),
		Now:           func() time.Time { return testTime },
	}
	request := CreatePaymentRequest{
		IdempotencyKey: "ambiguous-key",
		OrderReference: "ambiguous-order",
		AmountKES:      400,
		MSISDN:         "254712345678",
	}
	state, err := service.CreatePayment(context.Background(), request)
	if err == nil {
		t.Fatal("ambiguous provider failure must be returned")
	}
	if state.Status != StatusUnknown || state.CheckoutRequestID != "" {
		t.Fatalf("ambiguous request state = %#v", state)
	}
	retried, retryErr := service.CreatePayment(context.Background(), request)
	if retryErr != nil {
		t.Fatal(retryErr)
	}
	if retried.PaymentID != state.PaymentID || retried.Status != StatusUnknown {
		t.Fatalf("retry changed ambiguous payment: %#v", retried)
	}
	events, err := repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("ambiguous retry changed event count to %d", len(events))
	}
}

func TestPaymentServiceUnknownQueryResultDoesNotFailPayment(t *testing.T) {
	repository, err := OpenRepository(filepath.Join(t.TempDir(), "data"), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	simulator := NewSimulator()
	service := PaymentService{
		Repository:    repository,
		Provider:      simulator,
		MSISDNHMACKey: []byte(strings.Repeat("v", 32)),
		Now:           func() time.Time { return testTime },
	}
	state, err := service.CreatePayment(context.Background(), CreatePaymentRequest{
		IdempotencyKey: "unknown-key",
		OrderReference: "unknown-order",
		AmountKES:      400,
		MSISDN:         "254712345678",
	})
	if err != nil {
		t.Fatal(err)
	}
	unknown, err := service.Verify(context.Background(), state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if unknown.Status != StatusUnknown {
		t.Fatalf("unclassified query result status = %q, want unknown", unknown.Status)
	}
}

func TestPaymentServiceRejectsMSISDNWithNondigitCharacters(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	service := PaymentService{
		Repository:    repository,
		Provider:      NewSimulator(),
		MSISDNHMACKey: []byte(strings.Repeat("m", 32)),
	}
	if _, err := service.CreatePayment(context.Background(), CreatePaymentRequest{
		IdempotencyKey: "invalid-phone-key",
		OrderReference: "invalid-phone-order",
		AmountKES:      100,
		MSISDN:         "phone-254712345678",
	}); err == nil {
		t.Fatal("invalid characters in MSISDN must be rejected")
	}
	if ids := repository.PaymentIDs(); len(ids) != 0 {
		t.Fatalf("invalid MSISDN created payment streams: %v", ids)
	}
}

func TestPaymentServiceConfirmsReceiptPendingUntilCallbackOrStatementSuppliesReceipt(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	simulator := NewSimulator()
	service := &PaymentService{
		Repository:    repository,
		Provider:      simulator,
		MSISDNHMACKey: []byte(strings.Repeat("q", 32)),
		Now:           func() time.Time { return testTime },
	}
	state, err := service.CreatePayment(context.Background(), CreatePaymentRequest{
		IdempotencyKey: "pending-receipt-key",
		OrderReference: "pending-receipt-order",
		AmountKES:      1250,
		MSISDN:         "254712345678",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := simulator.SetQueryResponse(state.CheckoutRequestID, STKQueryResponse{
		ResultCode: "PASS",
		AmountKES:  1250,
	}); err != nil {
		t.Fatal(err)
	}
	verified, err := service.Verify(context.Background(), state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Status != StatusConfirmedReceiptPending || verified.ReceiptNumber != "" {
		t.Fatalf("query success without receipt state = %#v", verified)
	}
	payload, err := simulator.CallbackPayload(state.CheckoutRequestID, "0", "LATER-CALLBACK-RCP", 1250, "")
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := OpenCallbackInbox(t.TempDir(), []byte(strings.Repeat("x", 32)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.Persist(payload); err != nil {
		t.Fatal(err)
	}
	processor := CallbackProcessor{Repository: repository, Inbox: inbox, Now: func() time.Time {
		return testTime.Add(time.Minute)
	}}
	if processed, err := processor.ProcessPending(); err != nil || processed != 1 {
		t.Fatalf("process receipt callback: processed=%d err=%v", processed, err)
	}
	confirmed, err := repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.Status != StatusConfirmed || confirmed.ReceiptNumber != "LATER-CALLBACK-RCP" {
		t.Fatalf("receipt callback updated pending receipt incorrectly: %#v", confirmed)
	}
}

type failingProvider struct {
	err error
}

func (provider failingProvider) RequestSTK(context.Context, STKPushRequest) (STKPushResponse, error) {
	return STKPushResponse{}, provider.err
}

func (provider failingProvider) QuerySTK(context.Context, string) (STKQueryResponse, error) {
	return STKQueryResponse{}, provider.err
}
