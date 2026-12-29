package payment

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

var validInboxID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// CallbackInbox temporarily stores encrypted callback bodies until their
// sanitized payment event has been durably appended.
type CallbackInbox struct {
	directory string
	aead      cipher.AEAD
}

func OpenCallbackInbox(directory string, key []byte) (*CallbackInbox, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("callback inbox encryption key must contain exactly 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("initialize callback inbox encryption: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("initialize callback inbox authentication: %w", err)
	}
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, fmt.Errorf("resolve callback inbox directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0700); err != nil {
		return nil, fmt.Errorf("create callback inbox directory: %w", err)
	}
	if err := os.Chmod(absolute, 0700); err != nil {
		return nil, fmt.Errorf("set callback inbox permissions: %w", err)
	}
	inbox := &CallbackInbox{directory: filepath.Clean(absolute), aead: aead}
	ids, err := inbox.Pending()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, err := inbox.Read(id); err != nil {
			return nil, fmt.Errorf("verify existing callback inbox record %s: %w", id, err)
		}
	}
	return inbox, nil
}

func (inbox *CallbackInbox) Persist(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("callback payload cannot be empty")
	}
	nonce := make([]byte, inbox.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate callback inbox nonce: %w", err)
	}
	ciphertext := inbox.aead.Seal(nonce, nonce, raw, nil)
	idBytes := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, idBytes); err != nil {
		return "", fmt.Errorf("generate callback inbox ID: %w", err)
	}
	id := hex.EncodeToString(idBytes)

	temporary, err := os.CreateTemp(inbox.directory, ".callback-*")
	if err != nil {
		return "", fmt.Errorf("create encrypted callback inbox record: %w", err)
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
		return "", fmt.Errorf("set callback inbox record permissions: %w", err)
	}
	if err := writeAll(temporary, ciphertext); err != nil {
		_ = temporary.Close()
		return "", fmt.Errorf("write encrypted callback inbox record: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return "", fmt.Errorf("sync encrypted callback inbox record: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return "", fmt.Errorf("close encrypted callback inbox record: %w", err)
	}
	if err := os.Rename(temporaryPath, inbox.path(id)); err != nil {
		return "", fmt.Errorf("publish encrypted callback inbox record: %w", err)
	}
	published = true
	if err := syncDirectory(inbox.directory); err != nil {
		return "", fmt.Errorf("sync callback inbox directory: %w", err)
	}
	return id, nil
}

func (inbox *CallbackInbox) Pending() ([]string, error) {
	entries, err := os.ReadDir(inbox.directory)
	if err != nil {
		return nil, fmt.Errorf("read callback inbox: %w", err)
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil, fmt.Errorf("callback inbox contains a non-regular entry %q", entry.Name())
		}
		if !validInboxID.MatchString(entry.Name()) {
			return nil, fmt.Errorf("callback inbox contains unexpected entry %q", entry.Name())
		}
		ids = append(ids, entry.Name())
	}
	sort.Strings(ids)
	return ids, nil
}

func (inbox *CallbackInbox) Read(id string) ([]byte, error) {
	if !validInboxID.MatchString(id) {
		return nil, fmt.Errorf("invalid callback inbox ID %q", id)
	}
	path := inbox.path(id)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect callback inbox record: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("callback inbox record is not a regular file")
	}
	encrypted, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read encrypted callback inbox record: %w", err)
	}
	if len(encrypted) < inbox.aead.NonceSize()+inbox.aead.Overhead() {
		return nil, fmt.Errorf("encrypted callback inbox record is truncated")
	}
	nonce := encrypted[:inbox.aead.NonceSize()]
	raw, err := inbox.aead.Open(nil, nonce, encrypted[inbox.aead.NonceSize():], nil)
	if err != nil {
		return nil, fmt.Errorf("authenticate encrypted callback inbox record: %w", err)
	}
	return raw, nil
}

func (inbox *CallbackInbox) Delete(id string) error {
	if !validInboxID.MatchString(id) {
		return fmt.Errorf("invalid callback inbox ID %q", id)
	}
	if err := os.Remove(inbox.path(id)); err != nil {
		return fmt.Errorf("delete processed callback inbox record: %w", err)
	}
	if err := syncDirectory(inbox.directory); err != nil {
		return fmt.Errorf("sync callback inbox after delete: %w", err)
	}
	return nil
}

func (inbox *CallbackInbox) path(id string) string {
	return filepath.Join(inbox.directory, id)
}

func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := writer.Write(data)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	return errors.Join(syncErr, closeErr)
}
