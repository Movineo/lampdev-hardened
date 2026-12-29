package store

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// RecordHasher calculates the versioned history hash for ordered raw records.
type RecordHasher func([][]byte) (string, error)

// RecordLog provides the same newline-committed, sidecar-locked JSONL
// durability protocol as Log for versioned records owned by another package.
type RecordLog struct {
	mu       sync.Mutex
	path     string
	lockFile *os.File
	records  [][]byte
	hasher   RecordHasher
	failed   bool
	closed   bool
}

func OpenRecordLog(path string, hasher RecordHasher) (*RecordLog, error) {
	if hasher == nil {
		return nil, fmt.Errorf("record log history hasher cannot be nil")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve record log path: %w", err)
	}
	absolute = filepath.Clean(absolute)
	if err := os.MkdirAll(filepath.Dir(absolute), 0755); err != nil {
		return nil, fmt.Errorf("create record log directory: %w", err)
	}
	canonical, err := canonicalPath(absolute)
	if err != nil {
		return nil, fmt.Errorf("canonicalize record log path: %w", err)
	}
	lockFile, err := os.OpenFile(canonical+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open record log lock: %w", err)
	}
	if err := lockFile.Chmod(0600); err != nil {
		_ = lockFile.Close()
		return nil, fmt.Errorf("set record log lock permissions: %w", err)
	}
	log := &RecordLog{
		path:     canonical,
		lockFile: lockFile,
		hasher:   hasher,
		records:  make([][]byte, 0),
	}
	if err := log.withLockedFile(func(file *os.File) error {
		if err := log.load(file); err != nil {
			return err
		}
		if err := log.verifyPersistedHash(); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if len(log.records) != 0 {
				return fmt.Errorf("persisted record history hash is missing")
			}
			return log.persistHistoryHash()
		}
		return nil
	}); err != nil {
		_ = lockFile.Close()
		return nil, fmt.Errorf("initialize record log: %w", err)
	}
	return log, nil
}

func (log *RecordLog) Append(record []byte) error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.closed {
		return fmt.Errorf("record log is closed")
	}
	if log.failed {
		return fmt.Errorf("record log is in a failed state; reopen it")
	}
	if len(record) == 0 || len(record) > maxEventSize {
		return fmt.Errorf("record size must be between 1 and %d bytes", maxEventSize)
	}
	if bytes.ContainsAny(record, "\r\n") {
		return fmt.Errorf("record must contain exactly one JSONL record")
	}
	return log.withLockedFile(func(file *os.File) error {
		if err := log.load(file); err != nil {
			return err
		}
		if err := log.verifyPersistedHash(); err != nil {
			return fmt.Errorf("verify record log before append: %w", err)
		}
		if _, err := file.Seek(0, io.SeekEnd); err != nil {
			return fmt.Errorf("seek record log end: %w", err)
		}
		data := append(append([]byte(nil), record...), '\n')
		n, err := file.Write(data)
		if err != nil {
			log.failed = true
			return fmt.Errorf("append record log: %w", err)
		}
		if n != len(data) {
			log.failed = true
			return io.ErrShortWrite
		}
		if err := file.Sync(); err != nil {
			log.failed = true
			return fmt.Errorf("sync record log: %w", err)
		}
		log.records = append(log.records, append([]byte(nil), record...))
		if err := log.persistHistoryHash(); err != nil {
			log.failed = true
			return fmt.Errorf("persist record history hash: %w", err)
		}
		return nil
	})
}

func (log *RecordLog) ReadAll() (records [][]byte, retErr error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.closed {
		return nil, fmt.Errorf("record log is closed")
	}
	err := log.withLockedFile(func(file *os.File) error {
		if err := log.load(file); err != nil {
			return err
		}
		return log.verifyPersistedHash()
	})
	if err != nil {
		return nil, err
	}
	records = cloneRecords(log.records)
	return records, nil
}

func (log *RecordLog) VerifyHistory() error {
	_, err := log.ReadAll()
	return err
}

func (log *RecordLog) Close() error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.closed {
		return nil
	}
	log.closed = true
	if err := log.lockFile.Close(); err != nil {
		return fmt.Errorf("close record log lock: %w", err)
	}
	log.lockFile = nil
	return nil
}

func (log *RecordLog) withLockedFile(fn func(*os.File) error) (retErr error) {
	if log.lockFile == nil {
		return fmt.Errorf("record log lock is closed")
	}
	if err := syscall.Flock(int(log.lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock record log: %w", err)
	}
	file, openErr := os.OpenFile(log.path, os.O_CREATE|os.O_RDWR, 0600)
	if openErr == nil {
		if err := file.Chmod(0600); err != nil {
			retErr = fmt.Errorf("set record log permissions: %w", err)
		} else {
			retErr = fn(file)
		}
		closeErr := file.Close()
		if closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close record log: %w", closeErr))
		}
	} else {
		retErr = fmt.Errorf("open record log: %w", openErr)
	}
	unlockErr := syscall.Flock(int(log.lockFile.Fd()), syscall.LOCK_UN)
	if unlockErr != nil {
		retErr = errors.Join(retErr, fmt.Errorf("unlock record log: %w", unlockErr))
	}
	return retErr
}

func (log *RecordLog) load(file *os.File) error {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind record log: %w", err)
	}
	records := make([][]byte, 0)
	reader := bufio.NewReaderSize(file, 64*1024)
	var validOffset int64
	var pending []byte
	for {
		chunk, readErr := reader.ReadSlice('\n')
		pending = append(pending, chunk...)
		if len(pending) > maxEventSize+1 {
			return fmt.Errorf("record exceeds maximum size of %d bytes", maxEventSize)
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}
		if readErr == io.EOF {
			if len(pending) != 0 {
				if err := file.Truncate(validOffset); err != nil {
					return fmt.Errorf("truncate incomplete trailing record: %w", err)
				}
				if err := file.Sync(); err != nil {
					return fmt.Errorf("sync recovered record log: %w", err)
				}
			}
			break
		}
		if readErr != nil {
			return fmt.Errorf("read record log: %w", readErr)
		}
		record := append([]byte(nil), pending[:len(pending)-1]...)
		if len(record) == 0 {
			return fmt.Errorf("record log contains an empty line")
		}
		if record[len(record)-1] == '\r' {
			record = record[:len(record)-1]
		}
		records = append(records, record)
		validOffset += int64(len(pending))
		pending = pending[:0]
	}
	log.records = records
	return nil
}

func (log *RecordLog) historyHash() (string, error) {
	hash, err := log.hasher(cloneRecords(log.records))
	if err != nil {
		return "", err
	}
	if len(hash) != sha256.Size*2 {
		return "", fmt.Errorf("record history hasher returned a non-SHA-256 value")
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", fmt.Errorf("record history hasher returned invalid hex: %w", err)
	}
	return strings.ToLower(hash), nil
}

func (log *RecordLog) verifyPersistedHash() error {
	data, err := os.ReadFile(log.historyHashPath())
	if err != nil {
		return err
	}
	expected := strings.TrimSpace(string(data))
	actual, err := log.historyHash()
	if err != nil {
		return fmt.Errorf("hash record history: %w", err)
	}
	if expected != actual {
		return fmt.Errorf("record history hash mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

func (log *RecordLog) persistHistoryHash() error {
	hash, err := log.historyHash()
	if err != nil {
		return fmt.Errorf("hash record history: %w", err)
	}
	directory := filepath.Dir(log.historyHashPath())
	temporary, err := os.CreateTemp(directory, ".record-history-hash-*")
	if err != nil {
		return fmt.Errorf("create record history hash: %w", err)
	}
	temporaryPath := temporary.Name()
	published := false
	defer func() {
		if !published {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(0600); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("set record history hash permissions: %w", err)
	}
	data := []byte(hash + "\n")
	n, err := temporary.Write(data)
	if err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write record history hash: %w", err)
	}
	if n != len(data) {
		_ = temporary.Close()
		return io.ErrShortWrite
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync record history hash: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close record history hash: %w", err)
	}
	if err := os.Rename(temporaryPath, log.historyHashPath()); err != nil {
		return fmt.Errorf("publish record history hash: %w", err)
	}
	published = true
	directoryFile, err := os.Open(directory)
	if err != nil {
		return fmt.Errorf("open record log directory for sync: %w", err)
	}
	syncErr := directoryFile.Sync()
	closeErr := directoryFile.Close()
	if syncErr != nil || closeErr != nil {
		return fmt.Errorf("sync record log directory: %w", errors.Join(syncErr, closeErr))
	}
	return nil
}

func (log *RecordLog) historyHashPath() string {
	return log.path + ".sha256"
}

func cloneRecords(records [][]byte) [][]byte {
	cloned := make([][]byte, len(records))
	for index, record := range records {
		cloned[index] = append([]byte(nil), record...)
	}
	return cloned
}
