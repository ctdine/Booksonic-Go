package library

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanWithoutFFprobeReportsMissingDurations(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "chapter.mp3"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	repo := &memoryRepository{}
	scanner, err := NewScanner(root, repo, log.New(&logs, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	cleanupScanner(t, scanner)
	if err := scanner.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "audio durations unavailable: ffprobe") {
		t.Fatalf("missing ffprobe was not logged: %s", logs.String())
	}
	if len(repo.items) != 2 || repo.items[1].Duration != nil {
		t.Fatalf("unexpected duration for unprobed audio: %+v", repo.items)
	}
}
