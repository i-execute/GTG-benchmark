package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMenuReadsSharedInput(t *testing.T) {
	input := strings.NewReader("3\nq\n")
	var output bytes.Buffer
	_, err := Run(Config{Plain: true, Interactive: true}, input, &output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Environment") {
		t.Fatal(output.String())
	}
}

func TestLegacyResumeIsRefusedWithoutOverwrite(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "legacy.json")
	original := []byte(`{"schema":"gtg-bench/v1","mode":"fast","workers":1}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Run(Config{ResumePath: path, Plain: true}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "pairing not guaranteed") {
		t.Fatalf("resume error = %v", err)
	}
	actual, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, original) {
		t.Fatalf("legacy report was overwritten: %q", actual)
	}
}
