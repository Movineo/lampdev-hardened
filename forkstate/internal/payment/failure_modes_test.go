package payment

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDelayedCallbackRemainsQueuedUntilProcessorRuns(t *testing.T) {
	root := t.TempDir()
	repository, err := OpenRepository(filepath.Join(root, "data"), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state := createPendingReconciliationPayment(t, repository, "pay-delayed", "delayed-order", "delayed-key")
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := OpenCallbackInbox(filepath.Join(root, "inbox"), []byte(strings.Repeat("d", 32)))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := NewSimulator().CallbackPayload(state.CheckoutRequestID, "SUCCESS", "DELAYED-RCP", 1250, "254712345678")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.Persist(raw); err != nil {
		t.Fatal(err)
	}
	before, err := repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if before.Status != StatusPending || before.Sequence != state.Sequence {
		t.Fatalf("payment changed before delayed callback processing: %#v", before)
	}
	processor := CallbackProcessor{Repository: repository, Inbox: inbox, Now: func() time.Time {
		return testTime.Add(5 * time.Minute)
	}}
	processed, err := processor.ProcessPending()
	if err != nil || processed != 1 {
		t.Fatalf("process delayed callback: processed=%d err=%v payload=%s", processed, err, raw)
	}
	after, err := repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != StatusPending || after.ReceiptNumber != "" {
		t.Fatalf("delayed callback changed payment outcome: %#v", after)
	}
}

func TestSimulatorEmitsDuplicateCallbacksWithoutConfirming(t *testing.T) {
	root := t.TempDir()
	repository, err := OpenRepository(filepath.Join(root, "data"), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state := createPendingReconciliationPayment(t, repository, "pay-sim-duplicate", "sim-duplicate-order", "sim-duplicate-key")
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	simulator := NewSimulator()
	payload, err := simulator.CallbackPayload(state.CheckoutRequestID, "SUCCESS", "FAKE-RECEIPT", 1250, "254712345678")
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := OpenCallbackInbox(filepath.Join(root, "inbox"), []byte(strings.Repeat("z", 32)))
	if err != nil {
		t.Fatal(err)
	}
	if err := simulator.DeliverCallback(inbox, payload, 2); err != nil {
		t.Fatal(err)
	}
	processor := CallbackProcessor{Repository: repository, Inbox: inbox, Now: func() time.Time {
		return testTime.Add(time.Minute)
	}}
	processed, err := processor.ProcessPending()
	if err != nil || processed != 2 {
		t.Fatalf("process simulated duplicate callbacks: count=%d err=%v", processed, err)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusPending || state.ReceiptNumber != "" || len(state.CallbackHashes) != 1 {
		t.Fatalf("simulated duplicate callbacks changed payment outcome: %#v", state)
	}
}

func TestMissingCallbackIsRecoveredByVerificationPoll(t *testing.T) {
	now := testTime
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	simulator := NewSimulator()
	service := &PaymentService{
		Repository:    repository,
		Provider:      simulator,
		MSISDNHMACKey: []byte(strings.Repeat("n", 32)),
		Now:           func() time.Time { return now },
	}
	state, err := service.CreatePayment(context.Background(), CreatePaymentRequest{
		IdempotencyKey: "missing-callback-key",
		OrderReference: "missing-callback-order",
		AmountKES:      500,
		MSISDN:         "254712345678",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := simulator.SetQueryResponse(state.CheckoutRequestID, STKQueryResponse{
		ResultCode:    "PASS",
		ReceiptNumber: "MISSING-CB-RCP",
		AmountKES:     500,
	}); err != nil {
		t.Fatal(err)
	}
	poller := Poller{
		Service:      service,
		InitialDelay: time.Minute,
		BaseBackoff:  time.Minute,
		MaxBackoff:   4 * time.Minute,
		FinalWindow:  time.Hour,
	}
	now = now.Add(time.Minute)
	if err := poller.PollOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusConfirmed || state.ReceiptNumber != "MISSING-CB-RCP" {
		t.Fatalf("missing callback was not recovered: %#v", state)
	}
}

func TestOutOfOrderCallbacksStayBoundToTheirCheckoutIDs(t *testing.T) {
	root := t.TempDir()
	repository, err := OpenRepository(filepath.Join(root, "data"), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	first := createPendingReconciliationPayment(t, repository, "pay-first", "order-first", "key-first")
	second := createPendingReconciliationPayment(t, repository, "pay-second", "order-second", "key-second")
	first, err = repository.State(first.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	second, err = repository.State(second.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	simulator := NewSimulator()
	inbox, err := OpenCallbackInbox(filepath.Join(root, "inbox"), []byte(strings.Repeat("o", 32)))
	if err != nil {
		t.Fatal(err)
	}
	processor := CallbackProcessor{Repository: repository, Inbox: inbox, Now: func() time.Time {
		return testTime.Add(time.Minute)
	}}
	for _, state := range []State{second, first} {
		payload, err := simulator.CallbackPayload(state.CheckoutRequestID, "SUCCESS", "UNTRUSTED-"+state.PaymentID, 1250, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := simulator.DeliverCallback(inbox, payload, 1); err != nil {
			t.Fatal(err)
		}
		if processed, err := processor.ProcessPending(); err != nil || processed != 1 {
			t.Fatalf("process out-of-order callback: count=%d err=%v", processed, err)
		}
	}
	for _, paymentID := range []string{first.PaymentID, second.PaymentID} {
		state, err := repository.State(paymentID)
		if err != nil {
			t.Fatal(err)
		}
		if state.Status != StatusPending || state.ReceiptNumber != "" {
			t.Fatalf("out-of-order callback changed %s outcome: %#v", paymentID, state)
		}
	}
}

func TestSpoofedCallbackCannotConfirmPayment(t *testing.T) {
	root := t.TempDir()
	repository, err := OpenRepository(filepath.Join(root, "data"), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	state := createPendingReconciliationPayment(t, repository, "pay-spoof", "order-spoof", "key-spoof")
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	simulator := NewSimulator()
	payload, err := simulator.CallbackPayload(state.CheckoutRequestID, "SUCCESS", "FAKE-RECEIPT", 1250, "254712345678")
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := OpenCallbackInbox(filepath.Join(root, "inbox"), []byte(strings.Repeat("f", 32)))
	if err != nil {
		t.Fatal(err)
	}
	if err := simulator.DeliverCallback(inbox, payload, 1); err != nil {
		t.Fatal(err)
	}
	processor := CallbackProcessor{Repository: repository, Inbox: inbox, Now: func() time.Time {
		return testTime.Add(time.Minute)
	}}
	if processed, err := processor.ProcessPending(); err != nil || processed != 1 {
		t.Fatalf("process spoofed callback: count=%d err=%v", processed, err)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusPending || state.ReceiptNumber != "" {
		t.Fatalf("spoofed callback confirmed payment: %#v", state)
	}
}

func TestResultCode1037FollowedByLaterSuccess(t *testing.T) {
	now := testTime
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	simulator := NewSimulator()
	service := &PaymentService{
		Repository:    repository,
		Provider:      simulator,
		MSISDNHMACKey: []byte(strings.Repeat("s", 32)),
		Now:           func() time.Time { return now },
	}
	state, err := service.CreatePayment(context.Background(), CreatePaymentRequest{
		IdempotencyKey: "1037-key",
		OrderReference: "1037-order",
		AmountKES:      500,
		MSISDN:         "254712345678",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := simulator.SetQuerySequence(state.CheckoutRequestID,
		STKQueryResponse{ResultCode: "1037"},
		STKQueryResponse{ResultCode: "PASS", ReceiptNumber: "LATE-SUCCESS", AmountKES: 500},
	); err != nil {
		t.Fatal(err)
	}
	first, err := service.Verify(context.Background(), state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != StatusUnknown {
		t.Fatalf("1037 was treated as final: %#v", first)
	}
	now = now.Add(time.Minute)
	second, err := service.Verify(context.Background(), state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if second.Status != StatusConfirmed || second.ReceiptNumber != "LATE-SUCCESS" {
		t.Fatalf("later success did not confirm payment: %#v", second)
	}
}

func TestTimeoutLimboBecomesNeedsReviewNotFailure(t *testing.T) {
	now := testTime
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	simulator := NewSimulator()
	if err := simulator.SetNextPushError(errors.New("simulated network timeout")); err != nil {
		t.Fatal(err)
	}
	service := &PaymentService{
		Repository:    repository,
		Provider:      simulator,
		MSISDNHMACKey: []byte(strings.Repeat("t", 32)),
		Now:           func() time.Time { return now },
	}
	state, err := service.CreatePayment(context.Background(), CreatePaymentRequest{
		IdempotencyKey: "timeout-key",
		OrderReference: "timeout-order",
		AmountKES:      500,
		MSISDN:         "254712345678",
	})
	if err == nil || state.Status != StatusUnknown {
		t.Fatalf("ambiguous request status=%q err=%v", state.Status, err)
	}
	poller := Poller{
		Service:      service,
		InitialDelay: time.Minute,
		BaseBackoff:  time.Minute,
		MaxBackoff:   2 * time.Minute,
		FinalWindow:  30 * time.Minute,
	}
	now = now.Add(30 * time.Minute)
	if err := poller.PollOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusNeedsReview {
		t.Fatalf("timeout limbo state = %q, want needs_review", state.Status)
	}
	for _, event := range mustPaymentEvents(t, repository, state.PaymentID) {
		if event.Type == EventPaymentFailed {
			t.Fatal("timeout was auto-failed")
		}
	}
}

func FuzzCallbackShuffleAndDuplicationDoesNotChangeBusinessState(f *testing.F) {
	f.Add([]byte{0, 1, 2, 0, 2})
	f.Add([]byte{2, 2, 1, 0, 1, 2})
	f.Fuzz(func(t *testing.T, order []byte) {
		if len(order) > 64 {
			order = order[:64]
		}
		ledger := newTestLedger(t)
		createIntent(t, ledger, "pay-fuzz", "key-fuzz", "order-fuzz")
		startPush(t, ledger, "pay-fuzz", "attempt-fuzz", "merchant-fuzz", "checkout-fuzz")
		seen := [3]bool{}
		for _, value := range order {
			index := int(value % 3)
			seen[index] = true
			if _, err := ledger.AppendCallback("pay-fuzz", testTime, CallbackReceivedData{
				RawPayloadHash:    fmt.Sprintf("%064x", index+1),
				CheckoutRequestID: "checkout-fuzz",
				ResultCode:        "SUCCESS",
				ReceiptNumber:     "UNTRUSTED",
				AmountKES:         1250,
			}); err != nil {
				t.Fatal(err)
			}
		}
		for index, wasSeen := range seen {
			if !wasSeen {
				if _, err := ledger.AppendCallback("pay-fuzz", testTime, CallbackReceivedData{
					RawPayloadHash:    fmt.Sprintf("%064x", index+1),
					CheckoutRequestID: "checkout-fuzz",
					ResultCode:        "SUCCESS",
					ReceiptNumber:     "UNTRUSTED",
					AmountKES:         1250,
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
		state, err := ledger.State("pay-fuzz")
		if err != nil {
			t.Fatal(err)
		}
		baseline := State{
			PaymentID:         "pay-fuzz",
			IdempotencyKey:    "key-fuzz",
			OrderReference:    "order-fuzz",
			AmountKES:         1250,
			MSISDNMasked:      "******1234",
			MSISDNHash:        strings.Repeat("c", 64),
			Status:            StatusPending,
			AttemptID:         "attempt-fuzz",
			MerchantRequestID: "merchant-fuzz",
			CheckoutRequestID: "checkout-fuzz",
			CallbackHashes: []string{
				fmt.Sprintf("%064x", 1),
				fmt.Sprintf("%064x", 2),
				fmt.Sprintf("%064x", 3),
			},
		}
		state.Sequence = 0
		state.LastRecordedAt = time.Time{}
		baseline.Sequence = 0
		if !reflect.DeepEqual(state, baseline) {
			t.Fatalf("callback order/duplicates changed business state:\n got %#v\nwant %#v", state, baseline)
		}
		if state.Status == StatusConfirmed || state.ReceiptNumber != "" {
			t.Fatal("callback-only sequence credited a payment")
		}
	})
}

func mustPaymentEvents(t *testing.T, repository *Repository, paymentID string) []Event {
	t.Helper()
	events, err := repository.Events(paymentID)
	if err != nil {
		t.Fatal(err)
	}
	return events
}
