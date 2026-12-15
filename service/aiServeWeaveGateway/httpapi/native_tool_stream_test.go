package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeToolInputFragments(t *testing.T) {
	for _, tc := range []struct {
		initial string
		parts   []string
		want    string
	}{
		{"{}", []string{""}, "{}"},
		{"{ \t}", []string{"", "{", `"id":9007199254740993`, "}"}, `{"id":9007199254740993}`},
		{"{}", []string{"{}", ""}, "{}"},
		{`{"a":2}`, nil, `{"a":2}`},
	} {
		block := anthropicContentBlockJSON{Type: "tool_use", Input: json.RawMessage(tc.initial)}
		acc := newBlockText(block)
		for _, part := range tc.parts {
			acc.apply(&block, "input_json_delta", "", "", "", part)
		}
		if string(block.Input) != tc.want {
			t.Errorf("initial=%q parts=%q: got %s, want %s", tc.initial, tc.parts, block.Input, tc.want)
		}
	}
}

func TestNativeResponsesToolArguments(t *testing.T) {
	w := httptest.NewRecorder()
	o := &nativeResponsesOutput{w: w}
	for _, event := range []string{
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"a","name":"ping","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":""}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"b","name":"read_file","input":{ }}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"1}"}}`,
		`{"type":"content_block_stop","index":1}`,
	} {
		if err := o.event(decodeNativeEvent(t, event)); err != nil {
			t.Fatal(err)
		}
	}
	items := o.items.finish()
	if len(items) != 2 || items[0].Arguments == nil || items[1].Arguments == nil ||
		*items[0].Arguments != "{}" || *items[1].Arguments != `{"x":1}` ||
		items[1].Name != "read_file" || items[1].CallID != "b" || strings.Count(w.Body.String(), `"delta":"{}"`) != 1 {
		t.Fatalf("inconsistent tool arguments: %s", w.Body.String())
	}
}

func TestNativeToolStreamInterleaved(t *testing.T) {
	var tools nativeToolStream
	for _, tc := range []struct {
		data  string
		index int
		args  string
	}{
		{`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"a","name":"read","input":{}}}`, 0, ""},
		{`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"b","name":"ping","input":{"id":1}}}`, 1, `{"id":1}`},
		{`{"type":"content_block_stop","index":2}`, -1, ""},
		{`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{}"}}`, 0, "{}"},
		{`{"type":"content_block_stop","index":1}`, -1, ""},
		{`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"c","name":"ping","input":{}}}`, 2, ""},
		{`{"type":"content_block_stop","index":3}`, 2, "{}"},
		{`{"type":"content_block_stop","index":3}`, -1, ""},
	} {
		d, ok := tools.delta(decodeNativeEvent(t, tc.data))
		if ok != (tc.index >= 0) || ok && (d.Index != tc.index || d.Function.Arguments != tc.args) {
			t.Errorf("%s: delta=%+v emitted=%v", tc.data, d, ok)
		}
	}
}

func decodeNativeEvent(t *testing.T, data string) *nativeMessagesEvent {
	t.Helper()
	var event nativeMessagesEvent
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		t.Fatal(err)
	}
	return &event
}
