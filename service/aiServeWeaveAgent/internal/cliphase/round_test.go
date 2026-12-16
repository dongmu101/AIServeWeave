package cliphase

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
)

func TestRoundOnlyLogsKnownUsage(t *testing.T) {
	var buf bytes.Buffer
	r := NewRound(runtime.NewSystemClock())
	r.Tokens(json.RawMessage(`{"input":20,"read":0,"write":null,"other":"SECRET"}`), "input", "output", "read", "write")
	r.Log(reqid.WithValue(t.Context(), "req-42"), slog.New(slog.NewJSONHandler(&buf, nil)), "round", "cli", runtime.KindCodex, "model", "account", &runtime.RuntimeError{Code: runtime.ErrorUpstream, Message: "SECRET"})
	var row map[string]any
	if err := json.Unmarshal(buf.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "SECRET") || row["request_id"] != "req-42" || row["input_tokens"] != float64(20) || row["cache_read_tokens"] != float64(0) {
		t.Fatal("missing correlation, bad counters or leaked raw fields")
	}
	for _, name := range []string{"output_tokens", "cache_creation_tokens"} {
		if _, ok := row[name]; ok {
			t.Fatalf("invented %s", name)
		}
	}
}
