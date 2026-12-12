// Package wire implements JSON-RPC 2.0 over stdio using LSP-style Content-Length
// framing. It handles only transport and envelope parsing; serve dispatches methods.
package wire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"
)

const (
	// ProtocolVersion is the version the client negotiates in initialize.
	ProtocolVersion = 2
	jsonrpcVersion  = "2.0"

	maxHeaderBytes = 4 << 10 // 4 KiB
	maxBodyBytes   = 8 << 20 // 8 MiB
	// Leave room for a compact error envelope if the response is too large.
	maxIDBytes = maxBodyBytes - 256
)

// Standard JSON-RPC error codes and application-specific codes for protocol version 2.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603

	CodeOperationFailed  = -32000
	CodeGateConflict     = -32001
	CodeNotInitialized   = -32002
	CodeBusy             = -32003
	CodeScopeUnavailable = -32004
	CodeScopeConflict    = -32005
)

// Error represents a JSON-RPC error. The message is for humans; clients use
// code and, for application errors, data to decide how to respond.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Request holds a parsed request. ID is nil only when the id field is absent
// (a notification). The method handler validates named parameters.
type Request struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// IsNotification reports whether the request has no id. The server neither
// executes nor replies to such requests.
func (r Request) IsNotification() bool { return r.ID == nil }

type Result struct {
	ID     json.RawMessage
	Result any
}

type Failure struct {
	ID    json.RawMessage
	Error *Error
}

type Notification struct {
	Method string
	Params any
}

type resultDoc struct {
	Jsonrpc string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type failureDoc struct {
	Jsonrpc string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *Error          `json:"error"`
}

type notificationDoc struct {
	Jsonrpc string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type envelope struct {
	Jsonrpc json.RawMessage `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  json.RawMessage `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func invalidRequest(msg string) *Error {
	return &Error{Code: CodeInvalidRequest, Message: msg}
}

func invalidParams(msg string) *Error {
	return &Error{Code: CodeInvalidParams, Message: msg}
}

func parseError() *Error {
	return &Error{Code: CodeParseError, Message: "неверный JSON в UTF-8"}
}

// Decode parses a single complete JSON request. Batches, non-object values,
// null IDs, and invalid envelopes return CodeInvalidRequest. Invalid JSON
// syntax returns CodeParseError. The raw ID is preserved so it can be echoed exactly.
func Decode(data []byte) (Request, *Error) {
	if !utf8.Valid(data) || !json.Valid(data) {
		return Request{}, parseError()
	}
	trimmed := bytes.TrimSpace(data)
	if trimmed[0] == '[' {
		return Request{}, invalidRequest("пакетные запросы не поддерживаются")
	}
	if trimmed[0] != '{' {
		return Request{}, invalidRequest("запрос должен быть объектом")
	}

	var env envelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return Request{}, invalidRequest("неверный конверт запроса")
	}
	id, rpcErr := decodeID(env.ID)
	if rpcErr != nil {
		return Request{}, rpcErr
	}
	req := Request{ID: id, Params: env.Params}
	var version string
	if err := json.Unmarshal(env.Jsonrpc, &version); err != nil || version != jsonrpcVersion {
		return req, invalidRequest(`jsonrpc должен быть "2.0"`)
	}
	req.Method, rpcErr = decodeMethod(env.Method)
	if rpcErr != nil {
		return req, rpcErr
	}
	return req, nil
}

// decodeID returns nil for a missing field (a notification) but rejects an
// explicit null because version 1 accepts only string and numeric IDs.
// Numeric IDs are not converted to floating-point values.
func decodeID(raw json.RawMessage) (json.RawMessage, *Error) {
	if len(raw) == 0 {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, invalidRequest("id не должен быть null")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var probe any
	if err := dec.Decode(&probe); err != nil {
		return nil, invalidRequest("id должен быть строкой или числом")
	}
	switch probe.(type) {
	case string, json.Number:
		encoded, err := json.Marshal(raw)
		if err != nil || len(encoded) > maxIDBytes {
			return nil, invalidRequest("id не помещается в ответ")
		}
		return raw, nil
	default:
		return nil, invalidRequest("id должен быть строкой или числом")
	}
}

func decodeMethod(raw json.RawMessage) (string, *Error) {
	if len(raw) == 0 {
		return "", invalidRequest("метод обязателен")
	}
	var method string
	if err := json.Unmarshal(raw, &method); err != nil {
		return "", invalidRequest("метод должен быть строкой")
	}
	if method == "" {
		return "", invalidRequest("метод не должен быть пустым")
	}
	return method, nil
}

// DecodeParams decodes named parameters into dst. It treats omitted parameters
// as an empty object, accepts only objects, and rejects unknown fields.
func DecodeParams(raw json.RawMessage, dst any) *Error {
	params := raw
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage("{}")
	}
	if trimmed := bytes.TrimSpace(params); len(trimmed) == 0 || trimmed[0] != '{' {
		return invalidParams("параметры должны быть объектом")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return invalidParams("параметры должны быть одним объектом")
	}
	for _, raw := range fields {
		if bytes.Equal(raw, []byte("null")) {
			return invalidParams("параметры не должны содержать null")
		}
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return invalidParams("параметры: " + err.Error())
	}
	return nil
}

// Write encodes and frames a single message of type Result, Failure, or
// Notification. A nil response ID is encoded as null.
func Write(w io.Writer, msg any) error {
	var doc any
	switch m := msg.(type) {
	case Result:
		doc = resultDoc{Jsonrpc: jsonrpcVersion, ID: m.ID, Result: m.Result}
	case Failure:
		doc = failureDoc{Jsonrpc: jsonrpcVersion, ID: m.ID, Error: m.Error}
	case Notification:
		doc = notificationDoc{Jsonrpc: jsonrpcVersion, Method: m.Method, Params: m.Params}
	default:
		return fmt.Errorf("wire: неизвестный тип сообщения %T", msg)
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("собрать сообщение: %w", err)
	}
	if len(body) > maxBodyBytes {
		return ErrBodyTooLarge
	}
	return writeFrame(w, body)
}

func writeFrame(w io.Writer, body []byte) error {
	header := "Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n"
	n, err := io.WriteString(w, header)
	if err != nil {
		return fmt.Errorf("записать заголовок кадра: %w", err)
	}
	if n != len(header) {
		return io.ErrShortWrite
	}
	n, err = w.Write(body)
	if err != nil {
		return fmt.Errorf("записать тело кадра: %w", err)
	}
	if n != len(body) {
		return io.ErrShortWrite
	}
	return nil
}

// Framing errors let the connection distinguish a clean EOF between frames
// from a truncated or oversized frame.
var (
	ErrHeaderTooLarge = errors.New("заголовок кадра превышает предел")
	ErrBadHeader      = errors.New("заголовок Content-Length неверен")
	ErrBodyTooLarge   = errors.New("тело кадра превышает предел")
)

// Reader reads frames from a stream. Read returns io.EOF only at a clean end
// of stream between frames; a truncated frame yields io.ErrUnexpectedEOF.
type Reader struct {
	r *bufio.Reader
}

func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, maxHeaderBytes)}
}

func (r *Reader) Read() ([]byte, error) {
	header, err := r.readHeaders()
	if err != nil {
		return nil, err
	}
	size, err := parseContentLength(header)
	if err != nil {
		return nil, err
	}
	if size > maxBodyBytes {
		return nil, ErrBodyTooLarge
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r.r, body); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("прочитать тело кадра: %w", err)
	}
	return body, nil
}

func (r *Reader) readHeaders() ([]byte, error) {
	var buf []byte
	for len(buf) < maxHeaderBytes {
		b, err := r.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(buf) == 0 {
					return nil, io.EOF
				}
				return nil, io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("прочитать заголовок кадра: %w", err)
		}
		buf = append(buf, b)
		if bytes.HasSuffix(buf, []byte("\r\n\r\n")) {
			return buf, nil
		}
	}
	return nil, ErrHeaderTooLarge
}

func parseContentLength(header []byte) (int, error) {
	lines := bytes.Split(header, []byte("\r\n"))
	count := 0
	size := 0
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		if bytes.HasPrefix(line, []byte("Content-Length:")) {
			count++
			rest := bytes.TrimSpace(line[len("Content-Length:"):])
			n, err := strconv.Atoi(string(rest))
			if err != nil || n < 0 {
				return 0, ErrBadHeader
			}
			size = n
		}
	}
	if count != 1 {
		return 0, ErrBadHeader
	}
	return size, nil
}
