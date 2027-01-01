package payment

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// RuntimeHealth records poller and callback timestamps for the operations console.
// It never stores token or callback payload contents.
type RuntimeHealth struct {
	mu           sync.Mutex
	lastPollAt   time.Time
	lastPollErr  error
	lastCallback time.Time
}

func (health *RuntimeHealth) RecordPoll(at time.Time, err error) {
	if health == nil {
		return
	}
	health.mu.Lock()
	defer health.mu.Unlock()
	health.lastPollAt = at.UTC()
	health.lastPollErr = err
}

func (health *RuntimeHealth) RecordCallback(at time.Time) {
	if health == nil {
		return
	}
	health.mu.Lock()
	defer health.mu.Unlock()
	health.lastCallback = at.UTC()
}

func (health *RuntimeHealth) Snapshot() (lastPollAt time.Time, lastPollErr error, lastCallback time.Time) {
	if health == nil {
		return time.Time{}, nil, time.Time{}
	}
	health.mu.Lock()
	defer health.mu.Unlock()
	return health.lastPollAt, health.lastPollErr, health.lastCallback
}

type Poller struct {
	Service      *PaymentService
	Health       *RuntimeHealth
	InitialDelay time.Duration
	BaseBackoff  time.Duration
	MaxBackoff   time.Duration
	FinalWindow  time.Duration
}

// PollOnce verifies eligible payments and marks unresolved payments for
// review after the configured hard final window.
func (poller *Poller) PollOnce(ctx context.Context, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if poller.Service == nil || poller.Service.Repository == nil {
		return fmt.Errorf("payment poller requires a service and repository")
	}
	if poller.Service.Provider == nil {
		return fmt.Errorf("payment poller requires a provider")
	}
	if poller.InitialDelay <= 0 || poller.BaseBackoff <= 0 ||
		poller.MaxBackoff < poller.BaseBackoff || poller.FinalWindow <= 0 {
		return fmt.Errorf("payment poller delays and final window are invalid")
	}
	now = now.UTC()
	var pollErrors error
	for _, paymentID := range poller.Service.Repository.PaymentIDs() {
		if err := ctx.Err(); err != nil {
			return errors.Join(pollErrors, err)
		}
		state, err := poller.Service.Repository.State(paymentID)
		if err != nil {
			pollErrors = errors.Join(pollErrors, fmt.Errorf("read payment %s for polling: %w", paymentID, err))
			continue
		}
		if isFinal(state.Status) || state.Status == StatusNeedsReview || state.Status == StatusIntentCreated {
			continue
		}
		events, err := poller.Service.Repository.Events(paymentID)
		if err != nil {
			pollErrors = errors.Join(pollErrors, fmt.Errorf("read payment %s timeline for polling: %w", paymentID, err))
			continue
		}
		pushRequestedAt, requestCount, lastVerificationAt := pollingHistory(events)
		if pushRequestedAt.IsZero() {
			continue
		}
		elapsed := now.Sub(pushRequestedAt)
		if elapsed < 0 {
			continue
		}
		if elapsed >= poller.FinalWindow {
			_, err := poller.Service.Repository.AppendEvent(paymentID, now, EventPaymentMarkedUnknown, PaymentMarkedUnknownData{
				Reason:      "verification window elapsed without authoritative final evidence",
				NeedsReview: true,
			})
			if err != nil {
				pollErrors = errors.Join(pollErrors, fmt.Errorf("mark payment %s for review: %w", paymentID, err))
			}
			continue
		}
		if state.CheckoutRequestID == "" {
			continue
		}
		delay := poller.nextDelay(requestCount)
		lastAttemptAt := pushRequestedAt
		if !lastVerificationAt.IsZero() {
			lastAttemptAt = lastVerificationAt
		}
		if now.Sub(lastAttemptAt) < delay {
			continue
		}
		if state.Status == StatusVerifying {
			if _, err := poller.Service.Repository.AppendEvent(paymentID, now, EventPaymentMarkedUnknown, PaymentMarkedUnknownData{
				Reason:      "verification was interrupted before its result was recorded",
				NeedsReview: false,
			}); err != nil {
				pollErrors = errors.Join(pollErrors, fmt.Errorf("recover interrupted verification for %s: %w", paymentID, err))
				continue
			}
		}
		if _, err := poller.Service.Verify(ctx, paymentID); err != nil {
			pollErrors = errors.Join(pollErrors, fmt.Errorf("verify payment %s: %w", paymentID, err))
		}
	}
	poller.Health.RecordPoll(now, pollErrors)
	return pollErrors
}

func (poller *Poller) Run(ctx context.Context, interval time.Duration, onError func(error)) error {
	if interval <= 0 {
		return fmt.Errorf("payment polling interval must be positive")
	}
	if onError == nil {
		return fmt.Errorf("payment poller requires an error handler")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := poller.PollOnce(ctx, time.Now().UTC()); err != nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (poller *Poller) nextDelay(verificationRequests int) time.Duration {
	if verificationRequests <= 0 {
		return poller.InitialDelay
	}
	delay := poller.BaseBackoff
	for attempt := 1; attempt < verificationRequests; attempt++ {
		if delay >= poller.MaxBackoff/2 {
			return poller.MaxBackoff
		}
		delay *= 2
	}
	if delay > poller.MaxBackoff {
		return poller.MaxBackoff
	}
	return delay
}

func pollingHistory(events []Event) (pushRequestedAt time.Time, verificationRequests int, lastVerificationAt time.Time) {
	for _, event := range events {
		switch event.Type {
		case EventStkPushRequested:
			if pushRequestedAt.IsZero() {
				pushRequestedAt = event.RecordedAt
			}
		case EventVerificationRequested:
			verificationRequests++
			lastVerificationAt = event.RecordedAt
		}
	}
	return pushRequestedAt, verificationRequests, lastVerificationAt
}
