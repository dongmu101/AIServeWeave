package tunnelserver

import (
	"errors"
	"io"
	"testing"
	"testing/synctest"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
)

// A disconnect may leave frames queued behind the heartbeat whose ACK fails.
// The reader must exit even if the handler never takes another frame.
func TestControlReaderExitsAfterFailedHeartbeatAck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := New(Config{ReplicaID: "gw"})
		if err != nil {
			t.Fatal(err)
		}
		stream := &failedAckStream{remaining: 3}
		if err := s.serveControl(newNode("node", s), &controlSession{stream: stream}); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("heartbeat ACK: %v", err)
		}
		// synctest checks that every goroutine in this test terminates.
	})
}

type failedAckStream struct {
	tunnelv1.Tunnel_ControlServer
	remaining int
}

func (s *failedAckStream) Recv() (*tunnelv1.AgentControl, error) {
	if s.remaining == 0 {
		return nil, io.EOF
	}
	s.remaining--
	return &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Heartbeat{Heartbeat: &tunnelv1.Heartbeat{}}}, nil
}

func (*failedAckStream) Send(*tunnelv1.GatewayControl) error { return io.ErrClosedPipe }
