package tunnel

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc/credentials"

	"AIServeWeave/common/runtime"
)

type connectTimingKey struct{}

// connectTiming follows one Control stream through HelloAck. The Agent clock
// measures application phases. gRPC's background dials use monotonic wall
// time and contribute only observations completed while Control was opening.
type connectTiming struct {
	started        time.Time
	outageStart    time.Time
	backoffElapsed time.Duration
	retry          int
	phase          string
	phaseEnd       time.Time
	connected      bool
	disconnectedAt time.Time
	attrs          []slog.Attr
}

func (t *connectTiming) startPhase(clock runtime.Clock, phase string) time.Time {
	t.phase = phase
	return clock.Now()
}

func (t *connectTiming) endPhase(clock runtime.Clock, start time.Time) {
	t.phaseEnd = clock.Now()
	t.attrs = append(t.attrs, slog.Duration(t.phase, t.phaseEnd.Sub(start)))
}

func (t *connectTiming) failure(end time.Time) slog.Attr {
	if t.connected {
		if !t.disconnectedAt.IsZero() {
			return slog.Duration("disconnect_cleanup", end.Sub(t.disconnectedAt))
		}
		return slog.Attr{}
	}
	t.attrs = append(t.attrs, slog.String("failed_phase", t.phase))
	return t.logValue()
}

func (t *connectTiming) logValue() slog.Attr {
	attrs := []slog.Attr{slog.Int("retry", t.retry), slog.Duration("attempt_duration", t.phaseEnd.Sub(t.started))}
	if !t.outageStart.IsZero() {
		attrs = append(attrs, slog.Duration("backoff_elapsed", t.backoffElapsed),
			slog.Duration("since_disconnect", t.phaseEnd.Sub(t.outageStart)))
	}
	return slog.Attr{Key: "connect_timing", Value: slog.GroupValue(append(attrs, t.attrs...)...)}
}

type transportPhase struct {
	start, end time.Time
	success    bool
}

func (p transportPhase) completedDuring(start, end time.Time) bool {
	return !p.end.IsZero() && !p.end.Before(start) && !p.end.After(end)
}

// grpcConnectTiming observes only the control ClientConn. Inference and bulk
// handshakes run on separate connections and never appear in these logs.
type grpcConnectTiming struct {
	mu         sync.Mutex
	directDial transportPhase
	tls        transportPhase
}

func (t *grpcConnectTiming) observeDirectDial(dial DirectDial) DirectDial {
	return func(ctx context.Context, addr string) (net.Conn, error) {
		start := time.Now()
		conn, err := dial(ctx, addr)
		t.record(&t.directDial, transportPhase{start: start, end: time.Now(), success: err == nil})
		return conn, err
	}
}

func (t *grpcConnectTiming) record(latest *transportPhase, phase transportPhase) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if phase.end.After(latest.end) {
		*latest = phase
	}
}

func (t *grpcConnectTiming) attrs(start, end time.Time, streamOpened bool) []slog.Attr {
	t.mu.Lock()
	dial, tls := t.directDial, t.tls
	t.mu.Unlock()
	var attrs []slog.Attr
	if dial.completedDuring(start, end) {
		attrs = append(attrs, slog.Duration("direct_dial", dial.end.Sub(dial.start)), slog.Bool("direct_dial_success", dial.success))
	}
	if tls.completedDuring(start, end) {
		attrs = append(attrs, slog.Duration("tls_handshake", tls.end.Sub(tls.start)), slog.Bool("tls_handshake_success", tls.success))
		if !tls.start.Before(start) {
			attrs = append(attrs, slog.Duration("before_tls", tls.start.Sub(start)))
		}
		if tls.success && streamOpened {
			attrs = append(attrs, slog.Duration("after_tls", end.Sub(tls.end)))
		}
	}
	return attrs
}

type timedTunnelCredentials struct {
	credentials.TransportCredentials
	timing *grpcConnectTiming
}

func (c *timedTunnelCredentials) ClientHandshake(ctx context.Context, authority string, rawConn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	start := time.Now()
	conn, info, err := c.TransportCredentials.ClientHandshake(ctx, authority, rawConn)
	c.timing.record(&c.timing.tls, transportPhase{start: start, end: time.Now(), success: err == nil})
	return conn, info, err
}

func (c *timedTunnelCredentials) Clone() credentials.TransportCredentials {
	return &timedTunnelCredentials{TransportCredentials: c.TransportCredentials.Clone(), timing: c.timing}
}
