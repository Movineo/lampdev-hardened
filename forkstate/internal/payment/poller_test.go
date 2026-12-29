package payment

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPollerUsesDelayAndBackoffForVerification(t *testing.T) {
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
		MSISDNHMACKey: []byte(strings.Repeat("p", 32)),
		Now:           func() time.Time { return now },
	}
	state, err := service.CreatePayment(context.Background(), CreatePaymentRequest{
		IdempotencyKey: "poll-key",
		OrderReference: "poll-order",
		AmountKES:      900,
		MSISDN:         "254712345678",
	})
	if err != nil {
		t.Fatal(err)
	}
	poller := Poller{
		Service:      service,
		InitialDelay: time.Minute,
		BaseBackoff:  2 * time.Minute,
		MaxBackoff:   10 * time.Minute,
		FinalWindow:  time.Hour,
	}
	if err := poller.PollOnce(context.Background(), now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	events, err := repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if countEvents(events, EventVerificationRequested) != 0 {
		t.Fatal("poller verified before initial delay elapsed")
	}

	now = now.Add(time.Minute)
	if err := poller.PollOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	events, err = repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if countEvents(events, EventVerificationRequested) != 1 {
		t.Fatal("poller did not issue first verification")
	}
	if state, err = repository.State(state.PaymentID); err != nil || state.Status != StatusUnknown {
		t.Fatalf("unclassified query state=%#v err=%v", state, err)
	}

	now = now.Add(time.Minute)
	if err := poller.PollOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	events, err = repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if countEvents(events, EventVerificationRequested) != 1 {
		t.Fatal("poller ignored verification backoff")
	}
	now = now.Add(time.Minute)
	if err := poller.PollOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	events, err = repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if countEvents(events, EventVerificationRequested) != 2 {
		t.Fatal("poller did not retry after backoff elapsed")
	}
}

func TestPollerMarksUnresolvedPaymentNeedsReviewAtFinalWindow(t *testing.T) {
	now := testTime
	repository, err := OpenRepository(t.TempDir(), testRules())
	if err != nil {
		t.Fatal(err)
	}
	defer repository.Close()
	service := &PaymentService{
		Repository:    repository,
		Provider:      NewSimulator(),
		MSISDNHMACKey: []byte(strings.Repeat("r", 32)),
		Now:           func() time.Time { return now },
	}
	state, err := service.CreatePayment(context.Background(), CreatePaymentRequest{
		IdempotencyKey: "review-key",
		OrderReference: "review-order",
		AmountKES:      900,
		MSISDN:         "254712345678",
	})
	if err != nil {
		t.Fatal(err)
	}
	poller := Poller{
		Service:      service,
		InitialDelay: time.Minute,
		BaseBackoff:  time.Minute,
		MaxBackoff:   4 * time.Minute,
		FinalWindow:  time.Hour,
	}
	now = now.Add(time.Hour)
	if err := poller.PollOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	state, err = repository.State(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusNeedsReview {
		t.Fatalf("state after final verification window = %q", state.Status)
	}
	if err := poller.PollOnce(context.Background(), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	events, err := repository.Events(state.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	if countEvents(events, EventPaymentMarkedUnknown) != 1 {
		t.Fatal("poller repeatedly appended final-window review events")
	}
}

func countEvents(events []Event, eventType EventType) int {
	count := 0
	for _, event := range events {
		if event.Type == eventType {
			count++
		}
	}
	return count
}
