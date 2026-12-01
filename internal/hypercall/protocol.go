// Package hypercall carries bounded requests over an instance-bound transport.
package hypercall

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

type Opcode uint16

const (
	HostStatus Opcode = iota + 1
	HostLogs
	DataQuery
	ArtifactSync
	HostAction
	NetEgress
)

const (
	MaxRequest = 32 << 10
	MaxReply   = 256 << 10
	magic      = "CAH1"
)

type Request struct {
	ID     string          `json:"req_id"`
	Opcode Opcode          `json:"opcode"`
	Action string          `json:"action,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Reason string          `json:"reason,omitempty"`
}

type Response struct {
	ID     string          `json:"req_id"`
	Status string          `json:"status"`
	Data   json.RawMessage `json:"data,omitempty"`
	Code   string          `json:"error_code,omitempty"`
	Digest string          `json:"request_sha256,omitempty"`
}

func readFrame(r io.Reader, max uint32, into any) error {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[4:])
	if string(header[:4]) != magic || size == 0 || size > max {
		return errors.New("invalid hypercall frame header")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	return decode(data, into)
}

func writeFrame(w io.Writer, max int, input any) error {
	body, err := json.Marshal(input)
	if err != nil || len(body) > max {
		return errors.New("hypercall frame exceeds its limit")
	}
	var header [8]byte
	copy(header[:], magic)
	binary.BigEndian.PutUint32(header[4:], uint32(len(body)))
	if _, err := io.Copy(w, bytes.NewReader(header[:])); err != nil {
		return err
	}
	_, err = io.Copy(w, bytes.NewReader(body))
	return err
}

func decode(raw []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return errors.New("unexpected trailing hypercall payload")
	}
	return nil
}

func Call(conn io.ReadWriter, request Request) (Response, error) {
	var response Response
	if err := writeFrame(conn, MaxRequest, request); err != nil {
		return response, err
	}
	if err := readFrame(conn, MaxReply, &response); err != nil {
		return Response{}, err
	}
	if response.ID != request.ID {
		return Response{}, errors.New("hypercall response id mismatch")
	}
	return response, nil
}
