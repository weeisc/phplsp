package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// Transport reads and writes Content-Length framed JSON-RPC 2.0 messages.
type Transport struct {
	r  *bufio.Reader
	w  io.Writer
	mu sync.Mutex
}

func NewTransport(r io.Reader, w io.Writer) *Transport {
	return &Transport{
		r: bufio.NewReaderSize(r, 64*1024),
		w: w,
	}
}

// ReadMessage reads the next framed JSON-RPC message.
// Returns io.EOF cleanly when the stream ends before headers.
func (t *Transport) ReadMessage() (IncomingMessage, error) {
	contentLength := -1
	for {
		line, err := t.r.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && line == "" && contentLength == -1 {
				return IncomingMessage{}, io.EOF
			}
			return IncomingMessage{}, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		name := strings.TrimSpace(line[:colon])
		value := strings.TrimSpace(line[colon+1:])
		if strings.EqualFold(name, "Content-Length") {
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 {
				return IncomingMessage{}, fmt.Errorf("invalid Content-Length %q", value)
			}
			contentLength = n
		}
	}

	if contentLength < 0 {
		return IncomingMessage{}, errors.New("missing Content-Length header")
	}

	body := make([]byte, contentLength)
	if _, err := io.ReadFull(t.r, body); err != nil {
		return IncomingMessage{}, err
	}

	var msg IncomingMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		return IncomingMessage{}, fmt.Errorf("decode JSON-RPC message: %w", err)
	}
	return msg, nil
}

func (t *Transport) WriteJSON(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
	if _, err := io.WriteString(t.w, header); err != nil {
		return err
	}
	_, err = t.w.Write(payload)
	return err
}

func (t *Transport) SendResult(id json.RawMessage, result any) error {
	return t.WriteJSON(ResponseMessage{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func (t *Transport) SendError(id json.RawMessage, code int, message string) error {
	return t.WriteJSON(ResponseMessage{
		JSONRPC: "2.0",
		ID:      id,
		Error: &ResponseError{
			Code:    code,
			Message: message,
		},
	})
}

func (t *Transport) SendNotification(method string, params any) error {
	return t.WriteJSON(NotificationMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}
