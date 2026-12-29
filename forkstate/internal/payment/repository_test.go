package payment

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRepositoryPersistsAndRebuildsPaymentStreamsAndIndexes(t *testing.T) {
	root := t.TempDir()
	repository, err := OpenRepository(root, testRules())
	if err != nil {
		t.Fatal(err)
	}
	state, created, err := repository.CreateIntent("pay-1", testTime, PaymentIntentCreatedData{
		IdempotencyKey: "key-1",
		OrderReference: "order-1",
		AmountKES:      1250,
		MSISDNMasked:   MaskMSISDN("254712345678"),
		MSISDNHash:     strings.Repeat("c", 64),
	})
	if err != nil || !created || state.Status != StatusIntentCreated {
		t.Fatalf("create payment: state=%#v created=%v err=%v", state, created, err)
	}
	if _, created, err := repository.CreateIntent("different-id", testTime, PaymentIntentCreatedData{
		IdempotencyKey: "key-1",
		OrderReference: "order-1",
		AmountKES:      1250,
		MSISDNMasked:   MaskMSISDN("254712345678"),
		MSISDNHash:     strings.Repeat("c", 64),
	}); err != nil || created {
		t.Fatalf("idempotent create: created=%v err=%v", created, err)
	}
	if _, err := repository.AppendEvent("pay-1", testTime, EventStkPushRequested, StkPushRequestedData{
		AttemptID: "attempt-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendEvent("pay-1", testTime, EventStkPushAccepted, StkPushAcceptedData{
		AttemptID:         "attempt-1",
		MerchantRequestID: "merchant-1",
		CheckoutRequestID: "checkout-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendCallback("pay-1", testTime, CallbackReceivedData{
		RawPayloadHash:    strings.Repeat("a", 64),
		MerchantRequestID: "merchant-1",
		CheckoutRequestID: "checkout-1",
		ResultCode:        "PASS",
		ReceiptNumber:     "untrusted-callback-receipt",
		AmountKES:         1250,
	}); err != nil {
		t.Fatal(err)
	}
	historyHash, err := repository.HistoryHash("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.VerifyHistory("pay-1"); err != nil {
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}

	eventData, err := os.ReadFile(filepath.Join(root, "payments", "pay-1", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(eventData), "254712345678") {
		t.Fatal("raw MSISDN was persisted")
	}
	for path, want := range map[string]os.FileMode{
		root:                                     0700,
		filepath.Join(root, "payments"):          0700,
		filepath.Join(root, ".payguard.lock"):    0600,
		filepath.Join(root, "payments", "pay-1"): 0700,
		filepath.Join(root, "payments", "pay-1", "events.jsonl"): 0600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s permissions = %04o, want %04o", path, got, want)
		}
	}

	reopened, err := OpenRepository(root, testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	state, err = reopened.State("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusPending || state.Sequence != 4 {
		t.Fatalf("reopened payment state = %#v", state)
	}
	if paymentID, ok := reopened.FindByCheckoutRequestID("checkout-1"); !ok || paymentID != "pay-1" {
		t.Fatalf("rebuilt CheckoutRequestID index = %q, %v", paymentID, ok)
	}
	if paymentID, ok := reopened.FindByIdempotencyKey("key-1"); !ok || paymentID != "pay-1" {
		t.Fatalf("rebuilt idempotency index = %q, %v", paymentID, ok)
	}
	replayedHash, err := reopened.HistoryHash("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if replayedHash != historyHash {
		t.Fatalf("history hash after reopen = %s, want %s", replayedHash, historyHash)
	}
}

func TestRepositoryEnforcesSingleProcessOwnership(t *testing.T) {
	root := t.TempDir()
	first, err := OpenRepository(root, testRules())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRepository(root, testRules()); err == nil {
		t.Fatal("second process owner should be rejected")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := OpenRepository(root, testRules())
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRepositoryRejectsTamperedEventHistory(t *testing.T) {
	root := t.TempDir()
	repository, err := OpenRepository(root, testRules())
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := repository.CreateIntent("pay-1", testTime, PaymentIntentCreatedData{
		IdempotencyKey: "key-1",
		OrderReference: "order-1",
		AmountKES:      1250,
		MSISDNMasked:   "******1234",
		MSISDNHash:     strings.Repeat("c", 64),
	}); err != nil {
		t.Fatal(err)
	}
	if err := repository.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "payments", "pay-1", "events.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(data), `"amount_kes":1250`, `"amount_kes":1251`, 1)
	if err := os.WriteFile(path, []byte(tampered), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRepository(root, testRules()); err == nil {
		t.Fatal("tampered payment event history must fail to open")
	}
}

func TestConcurrentDuplicateCallbacksAreDurablySerialized(t *testing.T) {
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	if _, _, err := repository.CreateIntent("pay-concurrent", testTime, PaymentIntentCreatedData{
		IdempotencyKey: "concurrent-key",
		OrderReference: "concurrent-order",
		AmountKES:      1250,
		MSISDNMasked:   "******1234",
		MSISDNHash:     strings.Repeat("c", 64),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendEvent("pay-concurrent", testTime, EventStkPushRequested, StkPushRequestedData{
		AttemptID: "concurrent-attempt",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.AppendEvent("pay-concurrent", testTime, EventStkPushAccepted, StkPushAcceptedData{
		AttemptID:         "concurrent-attempt",
		MerchantRequestID: "concurrent-merchant",
		CheckoutRequestID: "concurrent-checkout",
	}); err != nil {
		t.Fatal(err)
	}

	const callbackCount = 16
	start := make(chan struct{})
	errors := make(chan error, callbackCount)
	var wait sync.WaitGroup
	for range callbackCount {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			_, err := repository.AppendCallback("pay-concurrent", testTime, CallbackReceivedData{
				RawPayloadHash:    strings.Repeat("f", 64),
				CheckoutRequestID: "concurrent-checkout",
				ResultCode:        "SUCCESS",
			})
			if err != nil {
				errors <- err
			}
		}()
	}
	close(start)
	wait.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
	state, err := repository.State("pay-concurrent")
	if err != nil {
		t.Fatal(err)
	}
	if state.Sequence != 3+callbackCount || len(state.CallbackHashes) != 1 || state.Status != StatusPending {
		t.Fatalf("concurrent callback state = %#v", state)
	}
	if err := repository.VerifyHistory("pay-concurrent"); err != nil {
		t.Fatal(err)
	}
}
