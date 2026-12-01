package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"time"

	"chat-agent/internal/hypercall"
)

func main() {
	status, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if status == "denied" || status == "error" {
		os.Exit(2)
	}
}

func run(argv []string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("usage: ca-hypercall status | logs | query | action")
	}
	flags := flag.NewFlagSet(argv[0], flag.ContinueOnError)
	requestID := flags.String("id", "", "reuse the ID when retrieving the outcome of the same action")
	req := hypercall.Request{}
	var params func() any
	switch argv[0] {
	case "status":
		req.Opcode = hypercall.HostStatus
	case "logs":
		req.Opcode = hypercall.HostLogs
		unit := flags.String("unit", "chat-agent.service", "approved systemd unit")
		lines := flags.Int("lines", 15, "maximum number of entries")
		params = func() any { return map[string]any{"unit": *unit, "lines": *lines} }
	case "query":
		req.Opcode = hypercall.DataQuery
		view := flags.String("view", "", "registered read-only projection")
		offset := flags.Int("offset", 0, "first row")
		limit := flags.Int("limit", 20, "maximum number of rows")
		params = func() any { return map[string]any{"view": *view, "offset": *offset, "limit": *limit} }
	case "action":
		req.Opcode = hypercall.HostAction
		flags.StringVar(&req.Action, "action", "", "registered maintenance action")
		flags.StringVar(&req.Reason, "reason", "", "purpose of the action")
	default:
		return "", fmt.Errorf("unknown hypercall command %q", argv[0])
	}
	if err := flags.Parse(argv[1:]); err != nil {
		return "", err
	}
	if flags.NArg() != 0 {
		return "", errors.New("unexpected positional arguments")
	}
	req.ID = *requestID
	if req.ID == "" {
		var id [16]byte
		_, _ = rand.Read(id[:])
		req.ID = hex.EncodeToString(id[:])
	}
	if params != nil {
		var err error
		req.Params, err = json.Marshal(params())
		if err != nil {
			return "", err
		}
	}
	const socket = "/run/ca/hypercall.sock"
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return "", err
	}
	reply, err := hypercall.Call(conn, req)
	if err != nil {
		return "", err
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return reply.Status, out.Encode(reply)
}
