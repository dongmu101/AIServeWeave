package httpapi

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func TestManagedCLIFailurePrivacy(t *testing.T) {
	for _, tc := range []struct {
		code             runtime.ErrorCode
		upstream, status int
	}{
		{runtime.ErrorUnauthorized, 0, 503}, {runtime.ErrorInvalidConfig, 0, 400}, {runtime.ErrorUpstream, 503, 503},
		{runtime.ErrorProtocol, 0, 502}, {runtime.ErrorRateLimited, 429, 429}, {runtime.ErrorBackpressure, 0, 429},
		{runtime.ErrorTimeout, 0, 504}, {runtime.ErrorResponseTooLarge, 413, 413},
	} {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		w := httptest.NewRecorder()
		e := &runtime.RuntimeError{Kind: runtime.KindCodex, Code: tc.code, StatusCode: tc.upstream, Message: "SECRET /operator/private", Operation: "SECRET"}
		if tc.code == runtime.ErrorRateLimited {
			e.RetryAfter = 1500 * time.Millisecond
		}
		handleDispatchError(w, logger, e)
		if w.Code != tc.status || strings.Contains(buf.String()+w.Body.String(), "SECRET") {
			t.Fatalf("%s: status=%d or unsafe response", tc.code, w.Code)
		}
		if tc.code == runtime.ErrorRateLimited && (w.Header().Get("Retry-After") != "2" || strings.Contains(w.Body.String(), "capacity")) {
			t.Fatal(w.Body.String())
		}
	}
}
