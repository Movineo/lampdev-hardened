package payment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type demoEnvironment struct {
	repository *Repository
	simulator  *Simulator
	service    *PaymentService
	inbox      *CallbackInbox
	processor  *CallbackProcessor
	now        time.Time
}

func RunFailureModeDemo(writer io.Writer) (retErr error) {
	root, err := os.MkdirTemp("", "payguard-failure-demo-")
	if err != nil {
		return fmt.Errorf("create simulator demo directory: %w", err)
	}
	defer func() {
		retErr = errors.Join(retErr, os.RemoveAll(root))
	}()

	modes := []string{
		"duplicate callbacks",
		"delayed callbacks",
		"missing callbacks",
		"out-of-order callbacks",
		"spoofed callbacks",
		"1037 followed by later success",
		"timeout limbo",
	}
	for _, mode := range modes {
		environment, err := newDemoEnvironment(filepath.Join(root, filepath.Clean(mode)))
		if err != nil {
			return err
		}
		finish := func(primary error) error {
			return errors.Join(primary, environment.repository.Close())
		}
		paymentIDs, scenarioErr := runDemoMode(mode, environment)
		if scenarioErr != nil {
			return fmt.Errorf("run %s scenario: %w", mode, finish(scenarioErr))
		}
		if _, err := fmt.Fprintf(writer, "\n=== %s ===\n", mode); err != nil {
			return fmt.Errorf("write simulator demo: %w", finish(err))
		}
		for _, paymentID := range paymentIDs {
			if err := printDemoPayment(writer, environment, paymentID); err != nil {
				return fmt.Errorf("print %s payment: %w", paymentID, finish(err))
			}
		}
		if err := finish(nil); err != nil {
			return fmt.Errorf("run %s scenario: %w", mode, err)
		}
	}
	return nil
}

func newDemoEnvironment(root string) (*demoEnvironment, error) {
	randomKey := make([]byte, 32)
	if _, err := rand.Read(randomKey); err != nil {
		return nil, fmt.Errorf("generate demo privacy key: %w", err)
	}
	callbackKey := make([]byte, 32)
	if _, err := rand.Read(callbackKey); err != nil {
		return nil, fmt.Errorf("generate demo callback encryption key: %w", err)
	}
	repository, err := OpenRepository(filepath.Join(root, "data"), demoResultCodes())
	if err != nil {
		return nil, err
	}
	simulator := NewSimulator()
	environment := &demoEnvironment{
		repository: repository,
		simulator:  simulator,
		now:        time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
	}
	environment.service = &PaymentService{
		Repository:    repository,
		Provider:      simulator,
		MSISDNHMACKey: randomKey,
		CallbackURL:   "https://demo.invalid/webhooks/stk/local-demo-token",
		Now:           func() time.Time { return environment.now },
	}
	inbox, err := OpenCallbackInbox(filepath.Join(root, "inbox"), callbackKey)
	if err != nil {
		return nil, errors.Join(err, repository.Close())
	}
	environment.inbox = inbox
	environment.processor = &CallbackProcessor{
		Repository:    repository,
		Inbox:         inbox,
		MSISDNHMACKey: randomKey,
		Now:           func() time.Time { return environment.now },
	}
	return environment, nil
}

func runDemoMode(mode string, environment *demoEnvironment) ([]string, error) {
	request := CreatePaymentRequest{
		IdempotencyKey: "demo-" + hex.EncodeToString([]byte(mode)),
		OrderReference: "demo-order-" + hex.EncodeToString([]byte(mode)),
		AmountKES:      1250,
		MSISDN:         "254712345678",
	}
	switch mode {
	case "timeout limbo":
		if err := environment.simulator.SetNextPushError(fmt.Errorf("simulated network timeout")); err != nil {
			return nil, err
		}
		state, err := environment.service.CreatePayment(context.Background(), request)
		if err == nil || state.Status != StatusUnknown {
			return nil, fmt.Errorf("simulator did not produce an ambiguous STK timeout")
		}
		environment.now = environment.now.Add(30 * time.Minute)
		poller := demoPoller(environment, 15*time.Minute)
		if err := poller.PollOnce(context.Background(), environment.now); err != nil {
			return nil, err
		}
		return []string{state.PaymentID}, nil
	case "out-of-order callbacks":
		first, err := environment.service.CreatePayment(context.Background(), request)
		if err != nil {
			return nil, err
		}
		environment.now = environment.now.Add(time.Minute)
		secondRequest := request
		secondRequest.IdempotencyKey += "-second"
		secondRequest.OrderReference += "-second"
		second, err := environment.service.CreatePayment(context.Background(), secondRequest)
		if err != nil {
			return nil, err
		}
		environment.now = environment.now.Add(time.Minute)
		for _, state := range []State{second, first} {
			if err := emitDemoCallback(environment, state, "SIM_SUCCESS", "UNTRUSTED-"+state.PaymentID); err != nil {
				return nil, err
			}
			if _, err := environment.processor.ProcessPending(); err != nil {
				return nil, err
			}
		}
		return []string{first.PaymentID, second.PaymentID}, nil
	default:
	}

	state, err := environment.service.CreatePayment(context.Background(), request)
	if err != nil {
		return nil, err
	}
	switch mode {
	case "duplicate callbacks":
		if err := emitDemoCallbackCopies(environment, state, "SIM_SUCCESS", "UNTRUSTED", 2); err != nil {
			return nil, err
		}
		if _, err := environment.processor.ProcessPending(); err != nil {
			return nil, err
		}
	case "delayed callbacks":
		if err := emitDemoCallbackCopies(environment, state, "SIM_SUCCESS", "UNTRUSTED", 1); err != nil {
			return nil, err
		}
		environment.now = environment.now.Add(5 * time.Minute)
		if _, err := environment.processor.ProcessPending(); err != nil {
			return nil, err
		}
	case "missing callbacks":
		if err := environment.simulator.SetQueryResponse(state.CheckoutRequestID, STKQueryResponse{
			ResultCode:    "SIM_SUCCESS",
			ReceiptNumber: "DEMO-MISSING-CALLBACK-RECEIPT",
			AmountKES:     state.AmountKES,
		}); err != nil {
			return nil, err
		}
		environment.now = environment.now.Add(time.Minute)
		if err := demoPoller(environment, 15*time.Minute).PollOnce(context.Background(), environment.now); err != nil {
			return nil, err
		}
	case "spoofed callbacks":
		if err := emitDemoCallbackCopies(environment, state, "SIM_SUCCESS", "FAKE-RECEIPT", 1); err != nil {
			return nil, err
		}
		if _, err := environment.processor.ProcessPending(); err != nil {
			return nil, err
		}
	case "1037 followed by later success":
		if err := environment.simulator.SetQuerySequence(state.CheckoutRequestID,
			STKQueryResponse{ResultCode: "1037"},
			STKQueryResponse{ResultCode: "SIM_SUCCESS", ReceiptNumber: "DEMO-LATE-RECEIPT", AmountKES: state.AmountKES},
		); err != nil {
			return nil, err
		}
		if _, err := environment.service.Verify(context.Background(), state.PaymentID); err != nil {
			return nil, err
		}
		environment.now = environment.now.Add(time.Minute)
		if _, err := environment.service.Verify(context.Background(), state.PaymentID); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown simulator failure mode %q", mode)
	}
	return []string{state.PaymentID}, nil
}

func demoPoller(environment *demoEnvironment, finalWindow time.Duration) *Poller {
	return &Poller{
		Service:      environment.service,
		InitialDelay: time.Minute,
		BaseBackoff:  time.Minute,
		MaxBackoff:   5 * time.Minute,
		FinalWindow:  finalWindow,
	}
}

func emitDemoCallback(environment *demoEnvironment, state State, resultCode, receipt string) error {
	return emitDemoCallbackCopies(environment, state, resultCode, receipt, 1)
}

func emitDemoCallbackCopies(environment *demoEnvironment, state State, resultCode, receipt string, copies int) error {
	payload, err := environment.simulator.CallbackPayload(
		state.CheckoutRequestID,
		resultCode,
		receipt,
		state.AmountKES,
		"254712345678",
	)
	if err != nil {
		return err
	}
	return environment.simulator.DeliverCallback(environment.inbox, payload, copies)
}

func printDemoPayment(writer io.Writer, environment *demoEnvironment, paymentID string) error {
	state, err := environment.repository.State(paymentID)
	if err != nil {
		return err
	}
	events, err := environment.repository.Events(paymentID)
	if err != nil {
		return err
	}
	if err := environment.repository.VerifyHistory(paymentID); err != nil {
		return err
	}
	replayed, err := Replay(paymentID, events, environment.repository.ledger.table)
	if err != nil {
		return err
	}
	stateHash, err := StateHash(state)
	if err != nil {
		return err
	}
	replayHash, err := StateHash(replayed)
	if err != nil {
		return err
	}
	historyHash, err := HistoryHash(events)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(writer, "payment_id=%s\n", paymentID); err != nil {
		return err
	}
	for _, event := range events {
		payload, err := sanitizedPayload(event)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(writer, "  %02d %-26s %s\n", event.Sequence, event.Type, payload); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(writer,
		"  final_state=%s receipt=%s amount_kes=%d\n  state_hash=%s\n  replay_state_hash=%s\n  history_hash=%s\n  replay_matches=%t\n",
		state.Status,
		state.ReceiptNumber,
		state.AmountKES,
		stateHash,
		replayHash,
		historyHash,
		stateHash == replayHash,
	); err != nil {
		return err
	}
	return nil
}

func demoResultCodes() ResultCodeTable {
	return ResultCodeTable{
		SchemaVersion: 1,
		Version:       "simulator-demo-only-v1",
		Codes: map[string]ResultCodeRule{
			"SIM_SUCCESS": {
				Classification: ClassificationSuccess,
				Verified:       true,
				Source:         "synthetic local demo fixture only",
			},
			"1037": {
				Classification: ClassificationUnknownVerify,
				Verified:       false,
				Source:         "user-provided unofficial reference pack; demo only",
			},
		},
	}
}
