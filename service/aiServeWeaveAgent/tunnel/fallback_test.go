package tunnel

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Exercise Client.Run with an open control stream that accepts writes but
// delivers no acknowledgments. A new stream on the same path also stalls.
func TestFallbackAfterControlSilence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		hello, eof bool
		want       string
	}{
		{"heartbeat timeout", true, false, "default"},
		{"Hello timeout", false, false, "default"},
		{"peer EOF", false, true, "direct"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts []string
				open := func(path string) func() (Transport, error) {
					return func() (Transport, error) {
						return &controlPathStub{dial: func(ctx context.Context) (ControlStream, error) {
							attempts = append(attempts, path)
							switch len(attempts) {
							case 1:
								return nil, status.Error(codes.Unavailable, "default path down")
							case 2:
								return &silentControl{ctx: ctx, hello: tc.hello, eof: tc.eof}, nil
							default:
								// Stop deterministically on the first reconnect.
								return nil, status.Error(codes.PermissionDenied, "end of test")
							}
						}}, nil
					}
				}
				logger := slog.New(slog.DiscardHandler)
				transport, err := newFallbackTransport(open("default"), open("direct"), logger)
				if err != nil {
					t.Fatal(err)
				}
				defer transport.Close()
				c, err := NewClient(ClientConfig{NodeID: "node", Endpoint: "gw.example:443", Manager: &revManager{}, Logger: logger}, transport)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
				defer cancel()
				if err := c.Run(ctx); !IsFatal(err) {
					t.Fatalf("unexpected termination: %v", err)
				}
				if want := []string{"default", "direct", tc.want}; !slices.Equal(attempts, want) {
					t.Fatalf("control paths %v, want %v", attempts, want)
				}
			})
		})
	}
}

type controlPathStub struct {
	dial func(context.Context) (ControlStream, error)
}

func (p *controlPathStub) Control(ctx context.Context) (ControlStream, error) { return p.dial(ctx) }
func (*controlPathStub) Serve(context.Context) (ServeStream, error) {
	panic("no data slots configured")
}
func (*controlPathStub) Close() error { return nil }

type silentControl struct {
	ctx        context.Context
	hello, eof bool
}

func (*silentControl) Send(*tunnelv1.AgentControl) error { return nil }
func (*silentControl) CloseSend() error                  { return nil }
func (s *silentControl) Recv() (*tunnelv1.GatewayControl, error) {
	if s.eof {
		return nil, io.EOF
	}
	if s.hello {
		s.hello = false
		return &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ack{Ack: &tunnelv1.HelloAck{ReplicaId: "gw"}}}, nil
	}
	<-s.ctx.Done()
	return nil, s.ctx.Err()
}
