package webscript

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"chat-agent/internal/storage"
)

const receiptTTL = 24 * time.Hour
const maxReceiptsPerSession = 128
const maxReceiptBytes = 1 << 20

type operationReceipt struct {
	ID        string     `json:"id"`
	Digest    string     `json:"digest"`
	Started   time.Time  `json:"started"`
	Steps     int        `json:"steps"`
	StepsDone int        `json:"steps_done,omitempty"`
	Artifacts []Artifact `json:"artifacts,omitempty"`
	Terminal  *Envelope  `json:"terminal,omitempty"`
}

func (s *operationStore) receiptPath(session, id string) (string, error) {
	if !storage.ValidID(session) || !storage.ValidID(id) {
		return "", errors.New("invalid web operation receipt identity")
	}
	return filepath.Join(s.receipts, session, "web-operations", id+".json"), nil
}

func (s *operationStore) prepareReceipt(entry *operation) error {
	if s.receipts == "" {
		return nil
	}
	file, err := s.receiptPath(entry.session, entry.id)
	if err != nil {
		return err
	}
	parent := filepath.Dir(file)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	items, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	kept := 0
	for _, item := range items {
		if !item.Type().IsRegular() || filepath.Ext(item.Name()) != ".json" {
			continue
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		if info.ModTime().Before(s.now().Add(-receiptTTL)) {
			if err := os.Remove(filepath.Join(parent, item.Name())); err != nil {
				return err
			}
			continue
		}
		kept++
	}
	if kept >= maxReceiptsPerSession {
		return errors.New("web receipt capacity reached")
	}
	return s.writeReceipt(entry)
}

func (s *operationStore) writeReceipt(entry *operation) error {
	if s.receipts == "" {
		return nil
	}
	file, err := s.receiptPath(entry.session, entry.id)
	if err != nil {
		return err
	}
	receipt := operationReceipt{ID: entry.id, Digest: entry.digest, Started: entry.started, Steps: entry.stepCount, StepsDone: entry.stepsDone, Artifacts: entry.artifacts, Terminal: entry.envelope}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if len(raw) > maxReceiptBytes {
		return errors.New("web operation receipt is too large")
	}
	return storage.Replace(file, raw)
}

func (s *operationStore) readReceipt(session, id string) (*operation, error) {
	if s.receipts == "" {
		return nil, nil
	}
	path, err := s.receiptPath(session, id)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.ModTime().Before(s.now().Add(-receiptTTL)) {
		return nil, nil
	}
	var receipt operationReceipt
	if !info.Mode().IsRegular() || info.Size() > maxReceiptBytes || json.NewDecoder(io.LimitReader(file, maxReceiptBytes)).Decode(&receipt) != nil ||
		receipt.ID != id || len(receipt.Digest) != 64 {
		return nil, errors.New("invalid web operation receipt")
	}
	entry := &operation{id: id, session: session, digest: receipt.Digest, started: receipt.Started, stepCount: receipt.Steps, stepsDone: receipt.StepsDone,
		artifacts: receipt.Artifacts, envelope: receipt.Terminal, restored: true}
	if entry.envelope == nil {
		out := unknownReceipt(entry, "the host restarted before a terminal receipt was saved; verify the workspace or host operation before retrying")
		entry.envelope = &out
	}
	entry.status = entry.envelope.Status
	return entry, nil
}

func unknownReceipt(entry *operation, detail string) Envelope {
	out := newEnvelope(ActionRun, TargetStatic)
	out.OperationID = entry.id
	out.Status = StatusOutcomeUnknown
	out.Budget = &Budget{StepsUsed: entry.stepsDone, StepsLimit: entry.stepCount}
	out.Artifacts = append([]Artifact(nil), entry.artifacts...)
	out.Failure = failure(StageOperation, CodeOutcomeUnknown, detail)
	out.Next = nextFor(out.Failure)
	return out
}
