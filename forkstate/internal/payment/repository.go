package payment

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/Movineo/forkstate/internal/store"
)

var validPaymentID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// Repository coordinates durable per-payment JSONL streams and rebuildable
// in-memory indexes. One process owns the data directory at a time.
type Repository struct {
	mu       sync.RWMutex
	root     string
	payments string
	lockFile *os.File
	ledger   *Ledger
	logs     map[string]*store.RecordLog
	failed   bool
	closed   bool
}

func OpenRepository(root string, table ResultCodeTable) (*Repository, error) {
	ledger, err := NewLedger(table)
	if err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve payment repository path: %w", err)
	}
	absolute = filepath.Clean(absolute)
	if err := os.MkdirAll(absolute, 0700); err != nil {
		return nil, fmt.Errorf("create payment repository: %w", err)
	}
	if err := os.Chmod(absolute, 0700); err != nil {
		return nil, fmt.Errorf("set payment repository permissions: %w", err)
	}
	paymentsRoot := filepath.Join(absolute, "payments")
	if err := os.MkdirAll(paymentsRoot, 0700); err != nil {
		return nil, fmt.Errorf("create payment stream directory: %w", err)
	}
	if err := os.Chmod(paymentsRoot, 0700); err != nil {
		return nil, fmt.Errorf("set payment stream directory permissions: %w", err)
	}
	lockFile, err := os.OpenFile(filepath.Join(absolute, ".payguard.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open payment repository lock: %w", err)
	}
	if err := lockFile.Chmod(0600); err != nil {
		_ = lockFile.Close()
		return nil, fmt.Errorf("set payment repository lock permissions: %w", err)
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lockFile.Close()
		return nil, fmt.Errorf("payment repository is already owned by another process: %w", err)
	}

	repository := &Repository{
		root:     absolute,
		payments: paymentsRoot,
		lockFile: lockFile,
		ledger:   ledger,
		logs:     make(map[string]*store.RecordLog),
	}
	if err := repository.loadExisting(); err != nil {
		_ = repository.Close()
		return nil, fmt.Errorf("load payment repository: %w", err)
	}
	return repository, nil
}

func GeneratePaymentID() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("generate payment ID: %w", err)
	}
	return hex.EncodeToString(random), nil
}

func (repository *Repository) CreateIntent(
	paymentID string,
	recordedAt time.Time,
	data PaymentIntentCreatedData,
) (State, bool, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if err := repository.checkWritable(); err != nil {
		return State{}, false, err
	}
	if !validPaymentID.MatchString(paymentID) {
		return State{}, false, fmt.Errorf("invalid payment ID %q", paymentID)
	}
	candidate := repository.ledger.Clone()
	event, err := NewEvent(paymentID, 1, recordedAt, EventPaymentIntentCreated, data)
	if err != nil {
		return State{}, false, err
	}
	state, created, err := candidate.CreateIntent(event)
	if err != nil || !created {
		return state, created, err
	}
	if err := repository.persistEvent(event); err != nil {
		repository.failed = true
		return State{}, false, err
	}
	repository.ledger = candidate
	return state, true, nil
}

func (repository *Repository) AppendEvent(
	paymentID string,
	recordedAt time.Time,
	eventType EventType,
	payload any,
) (Event, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if err := repository.checkWritable(); err != nil {
		return Event{}, err
	}
	candidate := repository.ledger.Clone()
	state, err := candidate.State(paymentID)
	if err != nil {
		return Event{}, err
	}
	event, err := NewEvent(paymentID, state.Sequence+1, recordedAt, eventType, payload)
	if err != nil {
		return Event{}, err
	}
	if err := candidate.Append(event); err != nil {
		return Event{}, err
	}
	next, err := candidate.State(paymentID)
	if err != nil {
		return Event{}, err
	}
	if next.Sequence == state.Sequence {
		return event, nil
	}
	if err := repository.persistEvent(event); err != nil {
		repository.failed = true
		return Event{}, err
	}
	repository.ledger = candidate
	return event, nil
}

func (repository *Repository) AppendCallback(
	paymentID string,
	recordedAt time.Time,
	data CallbackReceivedData,
) (Event, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if err := repository.checkWritable(); err != nil {
		return Event{}, err
	}
	candidate := repository.ledger.Clone()
	event, err := candidate.AppendCallback(paymentID, recordedAt, data)
	if err != nil {
		return Event{}, err
	}
	if err := repository.persistEvent(event); err != nil {
		repository.failed = true
		return Event{}, err
	}
	repository.ledger = candidate
	return event, nil
}

func (repository *Repository) AppendVerificationResult(
	paymentID string,
	recordedAt time.Time,
	data VerificationResultData,
) (Event, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if err := repository.checkWritable(); err != nil {
		return Event{}, err
	}
	candidate := repository.ledger.Clone()
	event, err := candidate.AppendVerificationResult(paymentID, recordedAt, data)
	if err != nil {
		return Event{}, err
	}
	if err := repository.persistEvent(event); err != nil {
		repository.failed = true
		return Event{}, err
	}
	repository.ledger = candidate
	return event, nil
}

func (repository *Repository) State(paymentID string) (State, error) {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if err := repository.checkOpen(); err != nil {
		return State{}, err
	}
	return repository.ledger.State(paymentID)
}

func (repository *Repository) Events(paymentID string) ([]Event, error) {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if err := repository.checkOpen(); err != nil {
		return nil, err
	}
	return repository.ledger.Events(paymentID)
}

func (repository *Repository) Replay(paymentID string) (State, error) {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if err := repository.checkOpen(); err != nil {
		return State{}, err
	}
	events, err := repository.ledger.Events(paymentID)
	if err != nil {
		return State{}, err
	}
	return Replay(paymentID, events, repository.ledger.table)
}

func (repository *Repository) FindByCheckoutRequestID(checkoutID string) (string, bool) {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if repository.closed {
		return "", false
	}
	return repository.ledger.FindByCheckoutRequestID(checkoutID)
}

func (repository *Repository) FindByReceiptNumber(receipt string) (string, bool) {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if repository.closed {
		return "", false
	}
	return repository.ledger.FindByReceiptNumber(receipt)
}

func (repository *Repository) FindByIdempotencyKey(key string) (string, bool) {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if repository.closed {
		return "", false
	}
	return repository.ledger.FindByIdempotencyKey(key)
}

func (repository *Repository) FindByOrderReference(reference string) (string, bool) {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if repository.closed {
		return "", false
	}
	return repository.ledger.FindByOrderReference(reference)
}

func (repository *Repository) HistoryHash(paymentID string) (string, error) {
	events, err := repository.Events(paymentID)
	if err != nil {
		return "", err
	}
	return HistoryHash(events)
}

func (repository *Repository) VerifyHistory(paymentID string) error {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if err := repository.checkOpen(); err != nil {
		return err
	}
	events, err := repository.ledger.Events(paymentID)
	if err != nil {
		return err
	}
	log := repository.logs[paymentID]
	if log == nil {
		return fmt.Errorf("payment %q has no persisted event stream", paymentID)
	}
	if err := log.VerifyHistory(); err != nil {
		return err
	}
	records, err := log.ReadAll()
	if err != nil {
		return err
	}
	expected, err := HashPaymentRecords(records)
	if err != nil {
		return err
	}
	return VerifyHistory(events, expected)
}

func (repository *Repository) Close() error {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if repository.closed {
		return nil
	}
	repository.closed = true
	var closeErr error
	for paymentID, log := range repository.logs {
		if err := log.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("close payment %q log: %w", paymentID, err))
		}
	}
	repository.logs = nil
	unlockErr := syscall.Flock(int(repository.lockFile.Fd()), syscall.LOCK_UN)
	lockCloseErr := repository.lockFile.Close()
	return errors.Join(closeErr, unlockErr, lockCloseErr)
}

func (repository *Repository) loadExisting() error {
	entries, err := os.ReadDir(repository.payments)
	if err != nil {
		return fmt.Errorf("read payment stream directory: %w", err)
	}
	streams := make(map[string][]Event)
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("payment stream entry %q is a symbolic link", entry.Name())
		}
		if !entry.IsDir() {
			return fmt.Errorf("unexpected file in payment stream directory: %q", entry.Name())
		}
		paymentID := entry.Name()
		if !validPaymentID.MatchString(paymentID) {
			return fmt.Errorf("invalid payment stream directory %q", paymentID)
		}
		eventPath := filepath.Join(repository.payments, paymentID, "events.jsonl")
		info, err := os.Lstat(eventPath)
		if err != nil {
			if os.IsNotExist(err) {
				files, readErr := os.ReadDir(filepath.Join(repository.payments, paymentID))
				if readErr != nil {
					return readErr
				}
				if len(files) == 0 {
					continue
				}
				return fmt.Errorf("payment %q has files but no event stream", paymentID)
			}
			return fmt.Errorf("inspect payment %q event stream: %w", paymentID, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("payment %q event stream is not a regular file", paymentID)
		}
		log, err := store.OpenRecordLog(eventPath, HashPaymentRecords)
		if err != nil {
			return fmt.Errorf("open payment %q event stream: %w", paymentID, err)
		}
		repository.logs[paymentID] = log
		records, err := log.ReadAll()
		if err != nil {
			return fmt.Errorf("read payment %q event stream: %w", paymentID, err)
		}
		if len(records) == 0 {
			continue
		}
		events := make([]Event, len(records))
		for index, record := range records {
			event, err := DecodeEvent(record)
			if err != nil {
				return fmt.Errorf("decode payment %q event %d: %w", paymentID, index+1, err)
			}
			events[index] = event
		}
		streams[paymentID] = events
	}
	ledger, err := NewLedgerFromStreams(repository.ledger.table, streams)
	if err != nil {
		return fmt.Errorf("rebuild payment lookup index: %w", err)
	}
	repository.ledger = ledger
	return nil
}

func (repository *Repository) persistEvent(event Event) error {
	paymentID := event.PaymentID
	log := repository.logs[paymentID]
	if log == nil {
		if !validPaymentID.MatchString(paymentID) {
			return fmt.Errorf("invalid payment ID %q", paymentID)
		}
		directory := filepath.Join(repository.payments, paymentID)
		if err := os.MkdirAll(directory, 0700); err != nil {
			return fmt.Errorf("create payment stream directory: %w", err)
		}
		if err := os.Chmod(directory, 0700); err != nil {
			return fmt.Errorf("set payment stream directory permissions: %w", err)
		}
		var err error
		log, err = store.OpenRecordLog(filepath.Join(directory, "events.jsonl"), HashPaymentRecords)
		if err != nil {
			return fmt.Errorf("open payment event stream: %w", err)
		}
		repository.logs[paymentID] = log
	}
	data, err := event.CanonicalBytes()
	if err != nil {
		return err
	}
	if err := log.Append(data); err != nil {
		return fmt.Errorf("append payment event: %w", err)
	}
	return nil
}

func (repository *Repository) checkOpen() error {
	if repository.closed {
		return fmt.Errorf("payment repository is closed")
	}
	return nil
}

func (repository *Repository) checkWritable() error {
	if err := repository.checkOpen(); err != nil {
		return err
	}
	if repository.failed {
		return fmt.Errorf("payment repository is in a failed state; reopen it")
	}
	return nil
}

func HashPaymentRecords(records [][]byte) (string, error) {
	events := make([]Event, len(records))
	for index, record := range records {
		event, err := DecodeEvent(record)
		if err != nil {
			return "", fmt.Errorf("decode payment history record %d: %w", index+1, err)
		}
		events[index] = event
	}
	return HistoryHash(events)
}

func (repository *Repository) ResultCodeTable() ResultCodeTable {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if repository.closed {
		return ResultCodeTable{}
	}
	return repository.ledger.table.clone()
}

func (repository *Repository) PaymentIDs() []string {
	repository.mu.RLock()
	defer repository.mu.RUnlock()
	if repository.closed {
		return nil
	}
	ids := make([]string, 0, len(repository.ledger.states))
	for id := range repository.ledger.states {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
