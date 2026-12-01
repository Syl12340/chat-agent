package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"chat-agent/internal/localagent"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	workspace := flag.String("workspace", "", "absolute directory exposed to the local agent")
	state := flag.String("state", defaultState(), "absolute durable receipt file")
	actionsPath := flag.String("actions", "", "JSON file mapping action names to fixed argv arrays")
	server := flag.String("server", "", "HTTPS chat-agent origin")
	device := flag.String("device", "", "registered local agent device ID")
	tokenFile := flag.String("token-file", "", "file containing the device bearer token")
	stdio := flag.Bool("stdio", false, "read ca.local-agent.v1 tasks as JSON lines from stdin")
	flag.Parse()
	if *workspace == "" {
		return errors.New("-workspace is required")
	}
	guard, err := localagent.OpenGuard(*workspace)
	if err != nil {
		return err
	}
	defer guard.Close()
	store, err := localagent.OpenReceiptStore(*state)
	if err != nil {
		return err
	}
	actions, err := loadActions(*actionsPath)
	if err != nil {
		return err
	}
	executor := &localagent.Executor{Guard: guard, Store: store, Actions: actions, Timeout: 2 * time.Minute}
	if *stdio {
		return runStdio(executor)
	}
	if *server == "" || *device == "" || *tokenFile == "" {
		return errors.New("-server, -device and -token-file are required outside -stdio mode")
	}
	token, err := os.ReadFile(*tokenFile)
	if err != nil {
		return fmt.Errorf("read device token: %w", err)
	}
	actionNames := make([]string, 0, len(actions))
	for name := range actions {
		actionNames = append(actionNames, name)
	}
	sort.Strings(actionNames)
	carrier := &localagent.Carrier{BaseURL: *server, Device: *device, Token: strings.TrimSpace(string(token)), Actions: actionNames}
	if err := carrier.Validate(); err != nil {
		return err
	}
	ctx, stopAgent := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopAgent()
	// Only old servers without an upgrade endpoint select the legacy loop.
	for ctx.Err() == nil {
		err := carrier.RunStream(ctx, executor)
		if errors.Is(err, localagent.ErrStreamUnsupported) {
			break
		}
		if ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, err)
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	for {
		task, err := carrier.Claim(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			time.Sleep(3 * time.Second)
			continue
		}
		if task == nil {
			time.Sleep(time.Second)
			continue
		}
		executionContext, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					check, stop := context.WithTimeout(ctx, 5*time.Second)
					requested, err := carrier.CancelRequested(check, task.OperationID)
					stop()
					if err == nil && requested {
						cancel()
						return
					}
				}
			}
		}()
		receipt := executor.Execute(executionContext, *task)
		close(done)
		cancel()
		if receipt.Status == "completed" {
			for _, artifact := range receipt.Artifacts {
				file, openErr := guard.OpenArtifact(artifact.Path)
				if openErr == nil {
					openErr = carrier.UploadArtifact(ctx, receipt.OperationID, artifact, file)
					_ = file.Close()
				}
				if openErr != nil {
					receipt.Status = "failed"
					receipt.Error = "artifact upload failed: " + openErr.Error()
					receipt.Artifacts = nil
					break
				}
			}
		}
		for carrier.Complete(ctx, receipt) != nil {
			time.Sleep(3 * time.Second)
		}
	}
}

func runStdio(executor *localagent.Executor) error {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var task localagent.Task
		if json.Unmarshal(scanner.Bytes(), &task) != nil {
			return errors.New("stdin contains an invalid local agent task")
		}
		if err := encoder.Encode(executor.Execute(context.Background(), task)); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func loadActions(path string) (map[string][]string, error) {
	if path == "" {
		return map[string][]string{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	actions := map[string][]string{}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	if decoder.Decode(&actions) != nil || len(actions) > 32 {
		return nil, errors.New("invalid local action allow-list")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, errors.New("invalid local action allow-list")
	}
	for name, argv := range actions {
		if name == "" || len(name) > 64 || len(argv) == 0 || len(argv) > 32 || !filepath.IsAbs(argv[0]) {
			return nil, errors.New("each local action needs a name and fixed absolute executable")
		}
	}
	return actions, nil
}

func defaultState() string {
	base, err := os.UserConfigDir()
	if err != nil {
		path, _ := filepath.Abs("local-agent-state.json")
		return path
	}
	return filepath.Join(base, "chat-agent", "local-agent-state.json")
}
