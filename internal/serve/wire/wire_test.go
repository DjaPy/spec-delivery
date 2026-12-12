package wire

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
)

func frame(body string) []byte {
	return []byte("Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body)
}

func TestRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Write(&buf, Result{ID: json.RawMessage(`1`), Result: map[string]any{"ok": true}}))

	r := NewReader(&buf)
	body, err := r.Read()
	require.NoError(t, err)
	require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`, string(body))
}

func TestReaderSplitAndJoinedFrames(t *testing.T) {
	// Read two frames at once. The second contains Cyrillic text to check that
	// frame length is measured in bytes.
	first := `{"jsonrpc":"2.0","id":1,"method":"status"}`
	second := `{"jsonrpc":"2.0","id":2,"method":"gate/comment","params":{"text":"привет"}}`
	joined := append(frame(first), frame(second)...)
	third := frame(first)
	cut := len(third) / 2
	stream := io.MultiReader(bytes.NewReader(joined), bytes.NewReader(third[:cut]), bytes.NewReader(third[cut:]))

	r := NewReader(stream)
	body1, err := r.Read()
	require.NoError(t, err)
	require.Equal(t, first, string(body1))

	body2, err := r.Read()
	require.NoError(t, err)
	require.Equal(t, second, string(body2))

	body3, err := r.Read()
	require.NoError(t, err)
	require.Equal(t, first, string(body3))

	_, err = r.Read()
	require.ErrorIs(t, err, io.EOF)
}

func TestReaderTruncatedFrame(t *testing.T) {
	full := frame(`{"jsonrpc":"2.0","id":1,"method":"status"}`)
	truncated := full[:len(full)-3]
	r := NewReader(bytes.NewReader(truncated))
	_, err := r.Read()
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

func TestReaderBodyTooLarge(t *testing.T) {
	big := strings.Repeat("x", maxBodyBytes+1)
	r := NewReader(bytes.NewReader(frame(big)))
	_, err := r.Read()
	require.ErrorIs(t, err, ErrBodyTooLarge)
}

func TestReaderHeaderTooLarge(t *testing.T) {
	header := "X-Pad: " + strings.Repeat("y", maxHeaderBytes) + "\r\n\r\n"
	r := NewReader(bytes.NewReader([]byte(header)))
	_, err := r.Read()
	require.ErrorIs(t, err, ErrHeaderTooLarge)
}

func TestReaderRejectsUnterminatedOversizedHeader(t *testing.T) {
	// Reading past the buffer would mean waiting for a client that never sends CRLF.
	input := io.MultiReader(strings.NewReader(strings.Repeat("x", maxHeaderBytes)), iotest.ErrReader(io.ErrNoProgress))
	_, err := NewReader(input).Read()
	require.ErrorIs(t, err, ErrHeaderTooLarge)
}

func TestReaderBadContentLength(t *testing.T) {
	r := NewReader(bytes.NewReader([]byte("Content-Length: abc\r\n\r\n")))
	_, err := r.Read()
	require.ErrorIs(t, err, ErrBadHeader)
}

func TestReaderContentLengthExactlyOnce(t *testing.T) {
	r := NewReader(bytes.NewReader([]byte("Content-Length: 1\r\nContent-Length: 2\r\n\r\n{}")))
	_, err := r.Read()
	require.ErrorIs(t, err, ErrBadHeader)
}

func TestDecodeRequest(t *testing.T) {
	req, rpcErr := Decode([]byte(`{"jsonrpc":"2.0","id":7,"method":"status","params":{"change":"demo"}}`))
	require.Nil(t, rpcErr)
	require.Equal(t, "status", req.Method)
	require.Equal(t, "7", string(req.ID))
	require.False(t, req.IsNotification())
}

func TestDecodePreservesStringID(t *testing.T) {
	req, rpcErr := Decode([]byte(`{"jsonrpc":"2.0","id":"abc-1","method":"status"}`))
	require.Nil(t, rpcErr)
	require.Equal(t, `"abc-1"`, string(req.ID))
}

func TestDecodeRejectsIDTooLargeForAnError(t *testing.T) {
	id := strings.Repeat("x", maxIDBytes)
	body := []byte(`{"jsonrpc":"2.0","id":"` + id + `","method":"status"}`)
	require.Less(t, len(body), maxBodyBytes)
	req, rpcErr := Decode(body)
	require.Nil(t, req.ID)
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidRequest, rpcErr.Code)
}

func TestDecodeNotification(t *testing.T) {
	req, rpcErr := Decode([]byte(`{"jsonrpc":"2.0","method":"state/changed"}`))
	require.Nil(t, rpcErr)
	require.True(t, req.IsNotification())
	require.Equal(t, "state/changed", req.Method)
}

func TestDecodeNullIDRejected(t *testing.T) {
	_, rpcErr := Decode([]byte(`{"jsonrpc":"2.0","id":null,"method":"status"}`))
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidRequest, rpcErr.Code)
}

func TestDecodeBatchRejected(t *testing.T) {
	_, rpcErr := Decode([]byte(`[{"jsonrpc":"2.0","id":1,"method":"status"}]`))
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidRequest, rpcErr.Code)
}

func TestDecodeBadVersion(t *testing.T) {
	_, rpcErr := Decode([]byte(`{"jsonrpc":"1.0","id":1,"method":"status"}`))
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidRequest, rpcErr.Code)
}

func TestDecodeMissingMethod(t *testing.T) {
	_, rpcErr := Decode([]byte(`{"jsonrpc":"2.0","id":1}`))
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidRequest, rpcErr.Code)
}

func TestDecodeParseError(t *testing.T) {
	_, rpcErr := Decode([]byte(`{"jsonrpc":"2.0","id":1,`))
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeParseError, rpcErr.Code)
}

type statusParams struct {
	Change string `json:"change"`
}

func TestDecodeParams(t *testing.T) {
	var p statusParams
	rpcErr := DecodeParams(json.RawMessage(`{"change":"demo"}`), &p)
	require.Nil(t, rpcErr)
	require.Equal(t, "demo", p.Change)
}

func TestDecodeParamsDefaultEmpty(t *testing.T) {
	var p statusParams
	rpcErr := DecodeParams(nil, &p)
	require.Nil(t, rpcErr)
	require.Empty(t, p.Change)
}

func TestDecodeParamsUnknownField(t *testing.T) {
	var p statusParams
	rpcErr := DecodeParams(json.RawMessage(`{"change":"demo","extra":1}`), &p)
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidParams, rpcErr.Code)
}

func TestDecodeParamsNullFieldRejected(t *testing.T) {
	var p statusParams
	rpcErr := DecodeParams(json.RawMessage(`{"change":null}`), &p)
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidParams, rpcErr.Code)
}

func TestDecodeParamsArrayRejected(t *testing.T) {
	var p statusParams
	rpcErr := DecodeParams(json.RawMessage(`["demo"]`), &p)
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidParams, rpcErr.Code)
}

func TestDecodeParamsTrailingRejected(t *testing.T) {
	var p statusParams
	rpcErr := DecodeParams(json.RawMessage(`{"change":"demo"} {"x":1}`), &p)
	require.NotNil(t, rpcErr)
	require.Equal(t, CodeInvalidParams, rpcErr.Code)
}

func TestWriteNotification(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Write(&buf, Notification{Method: "state/changed", Params: map[string]any{"initial": false}}))
	r := NewReader(&buf)
	body, err := r.Read()
	require.NoError(t, err)
	require.JSONEq(t, `{"jsonrpc":"2.0","method":"state/changed","params":{"initial":false}}`, string(body))
}

func TestWriteFailure(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(
		t,
		Write(&buf, Failure{ID: json.RawMessage(`1`), Error: &Error{Code: CodeGateConflict, Message: "устарел"}}),
	)
	r := NewReader(&buf)
	body, err := r.Read()
	require.NoError(t, err)
	require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"устарел"}}`, string(body))
}

func TestWriteUnknownType(t *testing.T) {
	var buf bytes.Buffer
	require.Error(t, Write(&buf, struct{}{}))
}
