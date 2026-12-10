package tunnel

import (
	"log/slog"
	"testing"
	"time"
)

func TestGRPCConnectTimingUsesOnlyCurrentControlOpen(t *testing.T) {
	start := time.Now()
	end := start.Add(80 * time.Millisecond)
	timing := &grpcConnectTiming{
		directDial: transportPhase{start: start, end: start.Add(20 * time.Millisecond), success: true},
		tls:        transportPhase{start: start.Add(20 * time.Millisecond), end: start.Add(70 * time.Millisecond), success: true},
	}

	// A callback from a concurrent dial may record out of completion order.
	timing.record(&timing.tls, transportPhase{start: start.Add(time.Millisecond), end: start.Add(10 * time.Millisecond)})
	want := []slog.Attr{
		slog.Duration("direct_dial", 20*time.Millisecond),
		slog.Bool("direct_dial_success", true),
		slog.Duration("tls_handshake", 50*time.Millisecond),
		slog.Bool("tls_handshake_success", true),
		slog.Duration("before_tls", 20*time.Millisecond),
		slog.Duration("after_tls", 10*time.Millisecond),
	}
	if got := slog.GroupValue(timing.attrs(start, end, true)...); !got.Equal(slog.GroupValue(want...)) {
		t.Errorf("transport timings = %v, want %v", got, want)
	}
	if got := timing.attrs(end, end.Add(time.Millisecond), true); len(got) != 0 {
		t.Errorf("a later Control open reused previous transport timings: %v", got)
	}
}
