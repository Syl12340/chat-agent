package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"chat-agent/internal/storage"
)

var errInvalidLocalIndex = errors.New("invalid local operation index")

func decodeLocalQueue(raw []byte) (localQueueState, error) {
	var state localQueueState
	if err := json.Unmarshal(raw, &state); err != nil {
		// The original on-disk format was a bare array.
		var legacy []localOperationView
		if json.Unmarshal(raw, &legacy) != nil || legacy == nil {
			return localQueueState{}, errInvalidLocalIndex
		}
		state = localQueueState{Version: 2, Operations: legacy}
	}
	if state.Version <= 0 {
		return localQueueState{}, errInvalidLocalIndex
	}
	if state.Version != 2 && state.Version != 3 {
		// Never downgrade a future format by restoring a previous backup.
		return localQueueState{}, fmt.Errorf("unsupported local operation index version %d", state.Version)
	}
	if state.Operations == nil {
		return localQueueState{}, errInvalidLocalIndex
	}
	if state.Version == 2 {
		state.Tasks = nil
	}
	seen := make(map[string]bool, len(state.Operations))
	for _, op := range state.Operations {
		if !storage.ValidID(op.OperationID) || seen[op.OperationID] || op.Status == "" {
			return localQueueState{}, errInvalidLocalIndex
		}
		seen[op.OperationID] = true
	}
	return state, nil
}

func loadLocalQueue(path string) (localQueueState, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return localQueueState{}, err
	}
	raw, err := os.ReadFile(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err == nil {
		state, decodeErr := decodeLocalQueue(raw)
		if !errors.Is(decodeErr, errInvalidLocalIndex) {
			return state, decodeErr
		}
	} else if !missing {
		return localQueueState{}, err
	}
	backup, err := os.ReadFile(path + ".bak")
	if missing && errors.Is(err, os.ErrNotExist) {
		return localQueueState{}, nil
	}
	if err != nil {
		return localQueueState{}, fmt.Errorf("no usable local operation backup: %w", err)
	}
	state, err := decodeLocalQueue(backup)
	if err != nil {
		return localQueueState{}, err
	}
	if !missing {
		if err := storage.ReplaceDurable(fmt.Sprintf("%s.corrupt.%d", path, time.Now().UnixNano()), raw); err != nil {
			return localQueueState{}, err
		}
	}
	if err := storage.ReplaceDurable(path, backup); err != nil {
		return localQueueState{}, err
	}
	log.Print("local operation index restored from validated backup; no commands replayed")
	return state, nil
}

func writeLocalQueue(path string, raw []byte) error {
	// Invalidate the old mirror *before* committing, so even a crash during a
	// session deletion cannot restore deleted tasks from a stale generation.
	if err := os.Remove(path + ".bak"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := storage.Replace(path, raw); err != nil {
		return err
	}
	// The primary is already committed. Never roll it back in memory because
	// creating a redundant copy failed.
	if err := storage.ReplaceDurable(path+".bak", raw); err != nil {
		log.Printf("local operation index mirror unavailable: %v", err)
	}
	return nil
}
