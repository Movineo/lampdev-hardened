package branch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Movineo/forkstate/internal/engine"
	"github.com/Movineo/forkstate/internal/store"
)

const maxExportSize = 64 * 1024 * 1024

// ExportData is the versioned interchange format for one branch.
type ExportData struct {
	Version   int            `json:"version"`
	Metadata  Metadata       `json:"metadata"`
	BaseState engine.State   `json:"base_state"`
	Events    []engine.Event `json:"events"`
}

// Export writes a strict, self-contained branch archive.
func Export(root, name, path string) error {
	return withLifecycleLock(root, name, func() error {
		metadata, err := readMetadata(root, name)
		if err != nil {
			return err
		}

		var baseState engine.State
		if err := readJSON(filepath.Join(root, name, "base-state.json"), &baseState); err != nil {
			return err
		}
		if baseState == nil {
			baseState = engine.State{}
		}

		log, err := store.OpenLog(filepath.Join(root, name, "events.jsonl"))
		if err != nil {
			return fmt.Errorf("open branch history: %w", err)
		}
		events := log.Events()
		if err := log.Close(); err != nil {
			return fmt.Errorf("close branch history: %w", err)
		}

		if _, err := engine.Replay(baseState, events); err != nil {
			return fmt.Errorf("validate branch history: %w", err)
		}

		return writeExport(path, ExportData{
			Version:   1,
			Metadata:  metadata,
			BaseState: baseState,
			Events:    events,
		})
	})
}

// Import reads an archive and atomically creates a new branch. An empty name
// uses the archived branch name.
func Import(root, path, name string) (*Branch, error) {
	archive, err := readExport(path)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = archive.Metadata.Name
	}
	if !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid branch name %q", name)
	}
	archive.Metadata.Name = name
	if archive.Metadata.Parent != "" && !validName.MatchString(archive.Metadata.Parent) {
		return nil, fmt.Errorf("invalid parent branch name %q", archive.Metadata.Parent)
	}
	if _, err := engine.Replay(archive.BaseState, archive.Events); err != nil {
		return nil, fmt.Errorf("validate imported branch history: %w", err)
	}

	created, err := Create(
		root,
		name,
		archive.Metadata.Parent,
		archive.Metadata.ForkSequence,
		archive.BaseState,
	)
	if err != nil {
		return nil, fmt.Errorf("create imported branch: %w", err)
	}

	if err := withLifecycleLock(root, name, func() error {
		if err := created.log.ReplaceEvents(archive.Events); err != nil {
			return fmt.Errorf("publish imported history: %w", err)
		}
		return nil
	}); err != nil {
		_ = created.Close()
		_ = Delete(root, name)
		return nil, err
	}

	if archive.Metadata.Archived {
		if err := Archive(root, name); err != nil {
			_ = created.Close()
			_ = Delete(root, name)
			return nil, fmt.Errorf("archive imported branch: %w", err)
		}
	}

	return created, nil
}

func writeExport(path string, archive ExportData) error {
	data, err := json.MarshalIndent(archive, "", "  ")
	if err != nil {
		return fmt.Errorf("encode branch export: %w", err)
	}
	data = append(data, '\n')

	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0755); err != nil {
		return fmt.Errorf("create export directory: %w", err)
	}
	temporary, err := os.CreateTemp(directory, ".branch-export-*")
	if err != nil {
		return fmt.Errorf("create temporary export: %w", err)
	}
	temporaryPath := temporary.Name()
	published := false
	defer func() {
		if !published {
			_ = os.Remove(temporaryPath)
		}
	}()

	if err := temporary.Chmod(0644); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("set export permissions: %w", err)
	}
	n, err := temporary.Write(data)
	if err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write branch export: %w", err)
	}
	if n != len(data) {
		_ = temporary.Close()
		return fmt.Errorf("incomplete branch export write")
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync branch export: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close branch export: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("publish branch export: %w", err)
	}
	published = true
	return syncDirectory(directory)
}

func readExport(path string) (ExportData, error) {
	info, err := os.Stat(path)
	if err != nil {
		return ExportData{}, fmt.Errorf("stat branch export: %w", err)
	}
	if info.Size() > maxExportSize {
		return ExportData{}, fmt.Errorf(
			"branch export exceeds maximum size of %d bytes",
			maxExportSize,
		)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return ExportData{}, fmt.Errorf("read branch export: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var archive ExportData
	if err := decoder.Decode(&archive); err != nil {
		return ExportData{}, fmt.Errorf("decode branch export: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return ExportData{}, fmt.Errorf("branch export contains multiple JSON values")
		}
		return ExportData{}, fmt.Errorf("decode branch export trailing data: %w", err)
	}
	if archive.Version != 1 {
		return ExportData{}, fmt.Errorf("unsupported branch export version %d", archive.Version)
	}
	if archive.Metadata.Version != 1 || archive.Metadata.Name == "" {
		return ExportData{}, fmt.Errorf("invalid branch export metadata")
	}
	if archive.BaseState == nil {
		archive.BaseState = engine.State{}
	}
	return archive, nil
}
