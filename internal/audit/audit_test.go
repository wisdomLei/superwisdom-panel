package audit

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "actions.jsonl")
	logger, err := Open(path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = logger.Close() })

	event := Event{
		Actor:     "admin",
		RemoteIP:  "192.0.2.50",
		Action:    "start",
		ServiceID: "sample-app",
		Result:    "succeeded",
		Message:   strings.Repeat("x", 1200),
	}
	if err := logger.Write(event); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		t.Fatal("audit file is empty")
	}
	var stored Event
	if err := json.Unmarshal(scanner.Bytes(), &stored); err != nil {
		t.Fatalf("decode audit line: %v", err)
	}
	if stored.Time.IsZero() || stored.Actor != "admin" || stored.ServiceID != "sample-app" {
		t.Fatalf("stored event = %#v", stored)
	}
	if len(stored.Message) != 1000 {
		t.Fatalf("message length = %d", len(stored.Message))
	}
	if scanner.Scan() {
		t.Fatal("expected exactly one audit line")
	}
}

func TestDisabledLogger(t *testing.T) {
	logger, err := Open("")
	if err != nil {
		t.Fatalf("Open(\"\") error = %v", err)
	}
	if logger.Enabled() {
		t.Fatal("empty logger is enabled")
	}
	if err := logger.Write(Event{Action: "start", ServiceID: "x", Result: "attempted"}); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}
