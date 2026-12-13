package telemetry

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordErrorAppendsJSONLines(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	rec := ErrorRecord{
		ID:             "req_test_1",
		Timestamp:      time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		RequestedModel: "model-a",
		Role:           "subagent",
		RootModelRef:   "prov/model-a",
		RootClass:      "CONTEXT",
		RootStatus:     400,
		RootSummary:    "context overflowed",
		Attempts:       2,
		SkippedContext: 1,
		LatencyMs:      42,
		Chain: []FallbackAttempt{
			{ModelRef: "prov/model-a", Class: "CONTEXT", StatusCode: 400, LatencyMs: 10},
			{ModelRef: "prov/model-b", Class: "QUOTA", StatusCode: 429, LatencyMs: 32},
		},
	}
	store.RecordError(rec)
	store.RecordError(ErrorRecord{ID: "req_test_2", RequestedModel: "model-b"})

	f, err := os.Open(filepath.Join(dir, errorsLogName))
	if err != nil {
		t.Fatalf("errors.jsonl not created: %v", err)
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if line := scanner.Text(); line != "" {
			lines = append(lines, line)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("expected 2 appended records, got %d", len(lines))
	}

	var got ErrorRecord
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatalf("unmarshal first record: %v", err)
	}
	if got.ID != rec.ID || got.RootClass != rec.RootClass || got.RootStatus != rec.RootStatus {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	if len(got.Chain) != 2 || got.Chain[1].Class != "QUOTA" || got.Chain[1].StatusCode != 429 {
		t.Fatalf("chain not preserved: %+v", got.Chain)
	}
	if got.SkippedContext != 1 {
		t.Fatalf("skippedContext not preserved: %+v", got)
	}

	var second ErrorRecord
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("unmarshal second record: %v", err)
	}
	if second.Timestamp.IsZero() {
		t.Fatalf("zero timestamp must be defaulted, got %+v", second)
	}
}

func TestRecordErrorWithoutFilePathIsNoop(t *testing.T) {
	store := NewStore("")
	store.RecordError(ErrorRecord{ID: "req_test_noop"})

	var nilStore *Store
	nilStore.RecordError(ErrorRecord{ID: "req_test_nil"})
}

func TestRecordNilStoreIsNoop(t *testing.T) {
	var nilStore *Store
	nilStore.Record(RequestEvent{ID: "req_test_nil", ModelRef: "prov/model"})
}

func TestRecordErrorCreatesMissingParentDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "telemetry")
	store := NewStore(dir)
	store.RecordError(ErrorRecord{ID: "req_test_mkdir"})

	if _, err := os.Stat(filepath.Join(dir, errorsLogName)); err != nil {
		t.Fatalf("expected errors.jsonl to be created in new dir: %v", err)
	}
}

func TestRecordErrorRotatesAtSizeCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, errorsLogName)
	if err := os.WriteFile(path, make([]byte, errorsLogMaxBytes), 0o600); err != nil {
		t.Fatalf("seed oversized log: %v", err)
	}
	store := NewStore(dir)
	store.RecordError(ErrorRecord{ID: "req_test_rot"})

	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("oversized log must be rotated to .1: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("fresh log missing after rotation: %v", err)
	}
	if info.Size() <= 0 || info.Size() >= errorsLogMaxBytes {
		t.Fatalf("fresh log must hold only the new record, size=%d", info.Size())
	}
}
