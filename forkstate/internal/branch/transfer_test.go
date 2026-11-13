package branch

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Movineo/forkstate/internal/engine"
)

func TestExportImportRoundTrip(t *testing.T) {
	root := t.TempDir()
	source, err := Create(root, "source", "parent", 3, engine.State{"balance": 100})
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Append(engine.Event{Type: "add", Key: "balance", Value: 25}); err != nil {
		t.Fatal(err)
	}
	source.Close()

	archivePath := filepath.Join(t.TempDir(), "source.json")
	if err := Export(root, "source", archivePath); err != nil {
		t.Fatal(err)
	}

	imported, err := Import(root, archivePath, "imported")
	if err != nil {
		t.Fatal(err)
	}
	defer imported.Close()

	if imported.Metadata().Parent != "parent" || imported.Metadata().ForkSequence != 3 {
		t.Fatalf("imported metadata = %#v", imported.Metadata())
	}
	state, err := imported.State()
	if err != nil {
		t.Fatal(err)
	}
	if state["balance"] != 125 {
		t.Fatalf("imported balance = %d, want 125", state["balance"])
	}
}

func TestImportRejectsMalformedAndDuplicateArchives(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "bad.json"), []byte(`{"version":1,"extra":true}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(root, filepath.Join(root, "bad.json"), "bad"); err == nil {
		t.Fatal("expected malformed archive to fail")
	}

	oversized := filepath.Join(root, "oversized.json")
	if err := os.WriteFile(oversized, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(oversized, maxExportSize+1); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(root, oversized, "oversized"); err == nil {
		t.Fatal("expected oversized archive to fail")
	}

	source, err := Create(root, "source", "", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	source.Close()
	archivePath := filepath.Join(root, "source.json")
	if err := Export(root, "source", archivePath); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(root, archivePath, "source"); err == nil {
		t.Fatal("expected duplicate import to fail")
	}
}
