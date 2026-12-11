package cli

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/observe"
)

func TestWriteWatchEventJSON(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(
		t,
		writeWatchEvent(
			&buf,
			observe.Event{Method: "state/changed", Params: observe.StateChanged{Initial: true}},
			true,
		),
	)

	var doc struct {
		Schema int    `json:"schema"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	require.Equal(t, 1, doc.Schema)
	require.Equal(t, "state/changed", doc.Method)
}

func TestWriteWatchEventJSONGatePending(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, writeWatchEvent(&buf, observe.Event{Method: "gate/pending", Params: observe.GatePending{
		Change: "demo", Step: "1", Attempt: 2, Post: "abc123",
	}}, true))

	var doc struct {
		Method string              `json:"method"`
		Params observe.GatePending `json:"params"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	require.Equal(t, "gate/pending", doc.Method)
	require.Equal(t, observe.GatePending{Change: "demo", Step: "1", Attempt: 2, Post: "abc123"}, doc.Params)
}

func TestWatchText(t *testing.T) {
	require.Equal(t, "наблюдение начато", watchText(observe.Event{Params: observe.StateChanged{Initial: true}}))
	require.Equal(t, "состояние изменилось", watchText(observe.Event{Params: observe.StateChanged{}}))
	require.Equal(
		t,
		"гейт demo 1: попытка 2, post abc",
		watchText(observe.Event{Params: observe.GatePending{Change: "demo", Step: "1", Attempt: 2, Post: "abc"}}),
	)
	require.Equal(
		t,
		"прогон r1 (step): running, этап agent",
		watchText(observe.Event{Params: observe.RunProgress{ID: "r1", Kind: "step", Phase: "agent", State: "running"}}),
	)
}
