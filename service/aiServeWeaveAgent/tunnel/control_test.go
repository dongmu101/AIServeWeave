package tunnel_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/agentupgradestatus"
	"AIServeWeave/common/cliusagestatus"
	"AIServeWeave/common/comfyuimanagedstatus"
	"AIServeWeave/common/modelpullstatus"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/tunnel"
	"AIServeWeave/service/aiServeWeaveAgent/tunnel/internal/tunneltest"
)

// isolateHeartbeat pushes the status timers out of the way so a test that
// drives the clock trips exactly one timer per jump.
func isolateHeartbeat(cfg *tunnel.ClientConfig) {
	cfg.HeartbeatInterval = 15 * time.Second
	cfg.StatusPollInterval = time.Hour
	cfg.StatusFullInterval = time.Hour
}

// isolateStatus does the same for the heartbeat.
func isolateStatus(cfg *tunnel.ClientConfig) {
	cfg.HeartbeatInterval = time.Hour
	cfg.StatusPollInterval = 2 * time.Second
	cfg.StatusFullInterval = 60 * time.Second
}

// snapshot builds a runtime snapshot for the status-report tests.
func snapshot(id string, state runtime.State, version string) runtime.Snapshot {
	return runtime.Snapshot{
		Descriptor: runtime.Descriptor{
			ID:            id,
			Kind:          runtime.Kind("ollama"),
			BaseURL:       "http://127.0.0.1:11434",
			MaxConcurrent: 4,
		},
		State:     state,
		Probe:     runtime.ProbeResult{Kind: runtime.Kind("ollama"), Version: version, ProbedAt: tunnelNow},
		Health:    runtime.HealthReport{State: state, CheckedAt: tunnelNow, Latency: 3 * time.Millisecond},
		Discovery: runtime.Discovery{Version: version, Models: []runtime.Model{{ID: "llama3"}}},
		UpdatedAt: tunnelNow,
	}
}

// expectNoStatus proves nothing was reported: a Ping is sent and the very next
// frame from the Agent must be the matching Pong. Any status report would have
// been queued ahead of it.
func expectNoStatus(f *clientFixture, sess *tunneltest.ControlSession, marker int64) {
	f.t.Helper()
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: marker}}})
	frame := f.recv(sess)
	if pong := frame.GetPong(); pong == nil || pong.GetSentUnixMs() != marker {
		f.t.Fatalf("expected only a Pong, got %v: the agent reported a status change that did not happen", frame)
	}
}

// -----------------------------------------------------------------------
// Heartbeat
// -----------------------------------------------------------------------

func TestControlHeartbeatRoundTrip(t *testing.T) {
	f := newClientFixture(t, isolateHeartbeat)
	f.start()
	sess := f.connect()

	f.advance(15*time.Second, 1)
	hb := f.recv(sess).GetHeartbeat()
	if hb == nil {
		t.Fatal("no heartbeat after one interval")
	}
	if got, want := hb.GetSentUnixMs(), tunnelNow.Add(15*time.Second).UnixMilli(); got != want {
		t.Errorf("heartbeat sent_unix_ms = %d, want %d", got, want)
	}

	// The round trip is measured from the echoed timestamp, so a slow replica
	// is visible without either side trusting the other's clock.
	f.advance(250*time.Millisecond, 0)
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_HbAck{HbAck: &tunnelv1.HeartbeatAck{
		SentUnixMs: hb.GetSentUnixMs(),
	}}})

	deadline := time.After(testTimeout)
	for f.client.HeartbeatRTT() == 0 {
		select {
		case <-deadline:
			t.Fatal("the heartbeat round trip was never recorded")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if got, want := f.client.HeartbeatRTT(), 250*time.Millisecond; got != want {
		t.Errorf("heartbeat rtt = %s, want %s", got, want)
	}
}

func TestControlUnansweredHeartbeatsDropTheTunnel(t *testing.T) {
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateHeartbeat(cfg)
		cfg.HeartbeatFailureThreshold = 3
	})
	f.start()
	sess := f.connect()

	// Three heartbeats go out unanswered; the fourth interval is when the
	// replica is declared dead. The Control stream is the liveness verdict,
	// so this is what takes the node out of that replica's candidates.
	for i := range 3 {
		f.advance(15*time.Second, 1)
		if hb := f.recv(sess).GetHeartbeat(); hb == nil {
			t.Fatalf("no heartbeat %d of 3", i+1)
		}
		if got := f.client.State(); got != tunnel.StateConnected {
			t.Fatalf("state after %d unanswered heartbeats = %s, want %s", i+1, got, tunnel.StateConnected)
		}
	}

	f.advance(15*time.Second, 0)
	f.waitState(tunnel.StateReconnecting)

	// A dead stream must be replaced, not abandoned.
	f.waitArmed(1) // the backoff timer
	f.advance(500*time.Millisecond, 0)
	next := f.accept()
	if hello := f.recv(next).GetHello(); hello == nil {
		t.Fatal("the tunnel did not re-handshake after the heartbeat timeout")
	}
}

func TestControlAnsweredHeartbeatsKeepTheTunnelUp(t *testing.T) {
	f := newClientFixture(t, isolateHeartbeat)
	f.start()
	sess := f.connect()

	for i := range 10 {
		f.advance(15*time.Second, 1)
		hb := f.recv(sess).GetHeartbeat()
		if hb == nil {
			t.Fatalf("no heartbeat in interval %d", i+1)
		}
		f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_HbAck{HbAck: &tunnelv1.HeartbeatAck{
			SentUnixMs: hb.GetSentUnixMs(),
		}}})
	}
	if got := f.client.State(); got != tunnel.StateConnected {
		t.Errorf("state after 10 answered heartbeats = %s, want %s", got, tunnel.StateConnected)
	}
}

func TestControlPingIsAnsweredWithPong(t *testing.T) {
	f := newClientFixture(t, isolateStatus)
	f.start()
	sess := f.connect()

	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: 1234}}})
	pong := f.recv(sess).GetPong()
	if pong == nil {
		t.Fatal("a Ping was not answered with a Pong")
	}
	if got, want := pong.GetSentUnixMs(), int64(1234); got != want {
		t.Errorf("pong sent_unix_ms = %d, want the ping's %d", got, want)
	}
}

// -----------------------------------------------------------------------
// Status reporting
// -----------------------------------------------------------------------

func TestControlReportsChangesImmediately(t *testing.T) {
	f := newClientFixture(t, isolateStatus)
	f.mgr.SetSnapshots(snapshot("ollama-local", runtime.StateHealthy, "0.5.1"))
	f.start()
	sess := f.connect()

	f.mgr.SetSnapshots(snapshot("ollama-local", runtime.StateUnhealthy, "0.5.1"))
	f.advance(2*time.Second, 1)

	st := f.recv(sess).GetStatus()
	if st == nil {
		t.Fatal("a state change was not reported")
	}
	if st.GetFull() {
		t.Error("a change-triggered report must not be marked full")
	}
	if got := len(st.GetSnapshots()); got != 1 {
		t.Fatalf("snapshots = %d, want 1: only what changed is sent", got)
	}
	if got, want := st.GetSnapshots()[0].GetState(), string(runtime.StateUnhealthy); got != want {
		t.Errorf("reported state = %q, want %q", got, want)
	}
}

func TestControlStaysQuietWhenNothingMaterialChanged(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(s runtime.Snapshot) runtime.Snapshot
	}{
		{
			name:   "nothing at all changed",
			mutate: func(s runtime.Snapshot) runtime.Snapshot { return s },
		},
		{
			name: "only the health-check timestamps moved",
			mutate: func(s runtime.Snapshot) runtime.Snapshot {
				s.UpdatedAt = s.UpdatedAt.Add(time.Minute)
				s.Health.CheckedAt = s.Health.CheckedAt.Add(time.Minute)
				s.Probe.ProbedAt = s.Probe.ProbedAt.Add(time.Minute)
				return s
			},
		},
		{
			name: "only the health-check latency moved",
			mutate: func(s runtime.Snapshot) runtime.Snapshot {
				s.Health.Latency = 47 * time.Millisecond
				return s
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := snapshot("ollama-local", runtime.StateHealthy, "0.5.1")
			f := newClientFixture(t, isolateStatus)
			f.mgr.SetSnapshots(base)
			f.start()
			sess := f.connect()

			// Every health check moves these fields; reporting on them would
			// turn the change-triggered report into a busy loop.
			f.mgr.SetSnapshots(tt.mutate(base))
			f.advance(2*time.Second, 1)
			expectNoStatus(f, sess, 7)
		})
	}
}

func TestControlReportsSetChangesInFull(t *testing.T) {
	tests := []struct {
		name  string
		after []runtime.Snapshot
		want  int
	}{
		{
			name:  "instance added",
			after: []runtime.Snapshot{snapshot("ollama-local", runtime.StateHealthy, "0.5.1"), snapshot("vllm-a", runtime.StateHealthy, "0.6.0")},
			want:  2,
		},
		{
			name:  "instance removed",
			after: nil,
			want:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newClientFixture(t, isolateStatus)
			f.mgr.SetSnapshots(snapshot("ollama-local", runtime.StateHealthy, "0.5.1"))
			f.start()
			sess := f.connect()

			f.mgr.SetSnapshots(tt.after...)
			f.advance(2*time.Second, 1)

			st := f.recv(sess).GetStatus()
			if st == nil {
				t.Fatal("a change to the instance set was not reported")
			}
			// A removal cannot be expressed by sending a subset, so any
			// change to the set is reported in full.
			if !st.GetFull() {
				t.Error("a change to the instance set must be reported in full")
			}
			if got := len(st.GetSnapshots()); got != tt.want {
				t.Errorf("snapshots = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestControlReconcilesPeriodicallyInFull(t *testing.T) {
	f := newClientFixture(t, isolateStatus)
	f.mgr.SetSnapshots(snapshot("ollama-local", runtime.StateHealthy, "0.5.1"))
	f.start()
	sess := f.connect()

	// 60s with nothing happening: the poll ticks stay silent and the
	// reconciliation carries everything.
	f.advance(60*time.Second, 2) // the status poll and the full report
	st := f.recv(sess).GetStatus()
	if st == nil {
		t.Fatal("no periodic reconciliation after 60s")
	}
	if !st.GetFull() {
		t.Error("the periodic reconciliation must be marked full")
	}
	if got := len(st.GetSnapshots()); got != 1 {
		t.Errorf("snapshots = %d, want 1", got)
	}
}

func withOllamaDeclaration(cfg *tunnel.ClientConfig) {
	isolateStatus(cfg)
	cfg.LocalRuntime = func(id string) (runtime.Config, bool) {
		return runtime.Config{ID: id, Kind: runtime.KindOllama, BaseURL: "http://127.0.0.1:11434"}, id == "ollama-local"
	}
}

func TestControlStatusCarriesNoCredentials(t *testing.T) {
	const apiKey = "sk-live-super-secret"
	const headerValue = "Bearer super-secret-header"

	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		withOllamaDeclaration(cfg)
		cfg.Secrets = secretResolverFunc(func(context.Context, string) (string, error) { return apiKey, nil })
	})
	f.start()
	sess := f.connect()

	// Install a runtime that does hold a credential, then report on it.
	f.send(sess, configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_ADD, &tunnelv1.RuntimeSpec{
		Id:        "ollama-local",
		Kind:      "ollama",
		BaseUrl:   "http://127.0.0.1:11434",
		ApiKeyRef: "secrets/ollama",
		Headers:   map[string]string{"Authorization": headerValue},
	}))

	adds := waitFor(t, func() []runtime.Config { return f.mgr.Adds() })
	if got := adds[0].APIKey; got != apiKey {
		t.Fatalf("resolved api key = %q, want the resolver's value", got)
	}
	f.mgr.SetSnapshots(snapshot("ollama-local", runtime.StateHealthy, "0.5.1"))

	// Everything the tunnel sends from here on must be free of both.
	for range 3 {
		frame := f.recv(sess)
		raw, err := proto.Marshal(frame)
		if err != nil {
			t.Fatalf("marshal frame: %v", err)
		}
		if strings.Contains(string(raw), apiKey) {
			t.Fatal("an API key crossed the tunnel")
		}
		if strings.Contains(string(raw), headerValue) {
			t.Fatal("a custom authorization header value crossed the tunnel")
		}
		if frame.GetStatus() != nil {
			return
		}
	}
	t.Fatal("no status report followed the configuration change")
}

// -----------------------------------------------------------------------
// Configuration from the control plane
// -----------------------------------------------------------------------

func configFrame(action tunnelv1.ConfigAction, spec *tunnelv1.RuntimeSpec) *tunnelv1.GatewayControl {
	cfg := &tunnelv1.RuntimeConfig{Action: action, Spec: spec}
	if spec != nil {
		cfg.RuntimeId = spec.GetId()
	}
	return &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Config{Config: cfg}}
}

// secretResolverFunc adapts a function to tunnel.SecretResolver.
type secretResolverFunc func(context.Context, string) (string, error)

func (f secretResolverFunc) Resolve(ctx context.Context, ref string) (string, error) {
	return f(ctx, ref)
}

// waitFor polls until get returns a non-empty slice, so a test does not have
// to guess how long an asynchronous apply takes.
func waitFor[T any](t *testing.T, get func() []T) []T {
	t.Helper()
	deadline := time.After(testTimeout)
	for {
		if got := get(); len(got) > 0 {
			return got
		}
		select {
		case <-deadline:
			t.Fatal("the expected manager call never happened")
			return nil
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

func TestControlAppliesRuntimeConfiguration(t *testing.T) {
	spec := &tunnelv1.RuntimeSpec{
		Id:      "ollama-local",
		Kind:    "ollama",
		BaseUrl: "http://127.0.0.1:11434",
	}

	tests := []struct {
		name   string
		frame  *tunnelv1.GatewayControl
		assert func(t *testing.T, m *tunneltest.Manager)
	}{
		{
			name:  "add",
			frame: configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_ADD, spec),
			assert: func(t *testing.T, m *tunneltest.Manager) {
				adds := waitFor(t, m.Adds)
				if got, want := adds[0].ID, "ollama-local"; got != want {
					t.Errorf("added runtime id = %q, want %q", got, want)
				}
				if got, want := adds[0].BaseURL, "http://127.0.0.1:11434"; got != want {
					t.Errorf("added base url = %q, want %q", got, want)
				}
			},
		},
		{
			name:  "replace",
			frame: configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_REPLACE, spec),
			assert: func(t *testing.T, m *tunneltest.Manager) {
				if got, want := waitFor(t, m.Replaces)[0].ID, "ollama-local"; got != want {
					t.Errorf("replaced runtime id = %q, want %q", got, want)
				}
			},
		},
		{
			name: "remove",
			frame: &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Config{Config: &tunnelv1.RuntimeConfig{
				Action:    tunnelv1.ConfigAction_CONFIG_ACTION_REMOVE,
				RuntimeId: "ollama-local",
			}}},
			assert: func(t *testing.T, m *tunneltest.Manager) {
				if got, want := waitFor(t, m.Removes)[0], "ollama-local"; got != want {
					t.Errorf("removed runtime id = %q, want %q", got, want)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newClientFixture(t, withOllamaDeclaration)
			f.start()
			sess := f.connect()

			f.send(sess, tt.frame)
			tt.assert(t, f.mgr)

			// There is no dedicated ack frame: the report that follows is how
			// the replica observes the outcome.
			if st := f.recv(sess).GetStatus(); st == nil || !st.GetFull() {
				t.Error("a configuration change must be followed by a full status report")
			}
		})
	}
}

func TestControlRefusesUnsafeConfiguration(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(cfg *tunnel.ClientConfig)
		frame   *tunnelv1.GatewayControl
		wantLog string
	}{
		{
			name:   "undeclared control-plane runtime",
			mutate: func(cfg *tunnel.ClientConfig) {},
			frame: configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_ADD, &tunnelv1.RuntimeSpec{
				Id:      "internal-scanner",
				Kind:    "ollama",
				BaseUrl: "http://10.0.0.1:8080",
			}),
		},
		{
			name:   "declared runtime with changed endpoint",
			mutate: func(cfg *tunnel.ClientConfig) {},
			frame: configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_ADD, &tunnelv1.RuntimeSpec{
				Id: "ollama-local", Kind: "ollama", BaseUrl: "http://127.0.0.1:11435",
			}),
		},
		{
			name:   "credential named with no resolver configured",
			mutate: func(cfg *tunnel.ClientConfig) {},
			frame: configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_ADD, &tunnelv1.RuntimeSpec{
				Id:        "ollama-local",
				Kind:      "ollama",
				BaseUrl:   "http://127.0.0.1:11434",
				ApiKeyRef: "secrets/ollama",
			}),
		},
		{
			name: "unresolvable credential",
			mutate: func(cfg *tunnel.ClientConfig) {
				cfg.Secrets = secretResolverFunc(func(context.Context, string) (string, error) {
					return "", errors.New("no such secret")
				})
			},
			frame: configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_ADD, &tunnelv1.RuntimeSpec{
				Id:        "ollama-local",
				Kind:      "ollama",
				BaseUrl:   "http://127.0.0.1:11434",
				ApiKeyRef: "secrets/missing",
			}),
		},
		{
			name:   "no action",
			mutate: func(cfg *tunnel.ClientConfig) {},
			frame: configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_UNSPECIFIED, &tunnelv1.RuntimeSpec{
				Id:      "ollama-local",
				Kind:    "ollama",
				BaseUrl: "http://127.0.0.1:11434",
			}),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
				withOllamaDeclaration(cfg)
				tt.mutate(cfg)
			})
			f.start()
			sess := f.connect()

			f.send(sess, tt.frame)

			// A rejected update must leave the manager untouched and the stream live.
			if st := f.recv(sess).GetStatus(); st == nil {
				t.Fatal("a refused configuration must still be followed by a status report")
			}
			if got := len(f.mgr.Adds()); got != 0 {
				t.Errorf("manager adds = %d, want 0", got)
			}
			if got := f.client.State(); got != tunnel.StateConnected {
				t.Errorf("state = %s, want %s: a bad configuration must not drop a healthy tunnel", got, tunnel.StateConnected)
			}
		})
	}
}

func TestControlSurvivesAFailedConfiguration(t *testing.T) {
	f := newClientFixture(t, withOllamaDeclaration)
	f.mgr.SetErrors(errors.New("probe failed"), nil, nil)
	f.start()
	sess := f.connect()

	f.send(sess, configFrame(tunnelv1.ConfigAction_CONFIG_ACTION_ADD, &tunnelv1.RuntimeSpec{
		Id:      "ollama-local",
		Kind:    "ollama",
		BaseUrl: "http://127.0.0.1:11434",
	}))
	waitFor(t, f.mgr.Adds)

	// The failure shows up as the instance's absence from the report, which
	// is exactly why the protocol has no separate ack frame.
	st := f.recv(sess).GetStatus()
	if st == nil {
		t.Fatal("a failed configuration was not followed by a status report")
	}
	if got := len(st.GetSnapshots()); got != 0 {
		t.Errorf("snapshots = %d, want 0: the runtime was never installed", got)
	}
	if got := f.client.State(); got != tunnel.StateConnected {
		t.Errorf("state = %s, want %s", got, tunnel.StateConnected)
	}
}

// -----------------------------------------------------------------------
// Roster and slot hints
// -----------------------------------------------------------------------

func TestControlForwardsRosterAndSlotHint(t *testing.T) {
	f := newClientFixture(t, isolateStatus)
	f.start()
	sess := f.connect()

	// The Client does not interpret either frame: the roster belongs to the
	// connection table (阶段 6) and the hint to the slot pool (阶段 4).
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Roster{Roster: &tunnelv1.GatewayRoster{
		Version: 7,
		Replicas: []*tunnelv1.GatewayReplica{
			{ReplicaId: "gw-1", Endpoint: "gw-1.example.com:8443", State: tunnelv1.ReplicaState_REPLICA_STATE_ACTIVE},
			{ReplicaId: "gw-2", Endpoint: "gw-2.example.com:8443", State: tunnelv1.ReplicaState_REPLICA_STATE_DRAINING},
		},
	}}})
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_SlotHint{SlotHint: &tunnelv1.SlotHint{
		MinSlots: 2, MaxSlots: 8, BulkSlots: 1,
	}}})

	select {
	case roster := <-f.rosters:
		if got, want := roster.GetVersion(), int64(7); got != want {
			t.Errorf("roster version = %d, want %d", got, want)
		}
		if got := len(roster.GetReplicas()); got != 2 {
			t.Errorf("roster replicas = %d, want 2", got)
		}
	case <-time.After(testTimeout):
		t.Fatal("the roster was not forwarded")
	}

	select {
	case hint := <-f.hints:
		if got, want := hint.GetMaxSlots(), int32(8); got != want {
			t.Errorf("slot hint max_slots = %d, want %d", got, want)
		}
	case <-time.After(testTimeout):
		t.Fatal("the slot hint was not forwarded")
	}

	if got := f.client.State(); got != tunnel.StateConnected {
		t.Errorf("state = %s, want %s", got, tunnel.StateConnected)
	}
}

// -----------------------------------------------------------------------
// Model pull (STATUS.md's P2 model distribution subtask 2)
// -----------------------------------------------------------------------

// fakeModelPuller is a tunnel.ModelPuller test double. It decouples what was
// requested (recorded in triggered, for assertions) from what Snapshot
// returns (set directly by the test), because the real Puller's state
// transitions are already covered by modelpull's own tests — this fixture
// only needs to prove the Control session dispatches and reports correctly.
type fakeModelPuller struct {
	mu        sync.Mutex
	triggered [][]string
	snapshot  []modelpullstatus.Status
}

func (f *fakeModelPuller) Trigger(names []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.triggered = append(f.triggered, append([]string(nil), names...))
}

func (f *fakeModelPuller) Snapshot() []modelpullstatus.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]modelpullstatus.Status(nil), f.snapshot...)
}

func (f *fakeModelPuller) setSnapshot(s []modelpullstatus.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshot = s
}

func (f *fakeModelPuller) triggeredCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.triggered...)
}

func TestControlModelPullTriggerForwardsAndReportsImmediately(t *testing.T) {
	puller := &fakeModelPuller{snapshot: []modelpullstatus.Status{{Name: "m1", State: modelpullstatus.StateUnspecified}}}
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateStatus(cfg)
		cfg.ModelPuller = puller
	})
	f.start()
	sess := f.connect()

	// connect() only drains the RuntimeStatus report; the initial
	// ModelPullReport control.go sends right after it is still sitting on
	// the stream.
	initial := f.recv(sess).GetModelPull()
	if initial == nil {
		t.Fatal("no initial ModelPullReport right after connecting")
	}
	if len(initial.GetPulls()) != 1 || initial.GetPulls()[0].GetName() != "m1" {
		t.Fatalf("initial report = %v, want one pull named m1", initial)
	}

	// Simulate what a real Puller.Trigger would have done to its own
	// Snapshot by the time the Control session reads it back.
	puller.setSnapshot([]modelpullstatus.Status{{Name: "m1", State: modelpullstatus.StatePending}})
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_ModelPullTrigger{ModelPullTrigger: &tunnelv1.ModelPullTrigger{
		Names: []string{"m1"},
	}}})

	report := f.recv(sess).GetModelPull()
	if report == nil {
		t.Fatal("no ModelPullReport followed the trigger")
	}
	if len(report.GetPulls()) != 1 || report.GetPulls()[0].GetState() != tunnelv1.ModelPullState_MODEL_PULL_STATE_PENDING {
		t.Fatalf("report = %v, want one pull in PENDING", report)
	}

	calls := puller.triggeredCalls()
	if len(calls) != 1 || len(calls[0]) != 1 || calls[0][0] != "m1" {
		t.Fatalf("Trigger calls = %v, want exactly one call with [m1]", calls)
	}
}

func TestControlModelPullUnknownNameNeverTouchesTheRealPuller(t *testing.T) {
	// A nil ModelPuller (the default when no manifest is configured) must
	// leave GatewayControl_ModelPullTrigger a harmless no-op: no report is
	// ever sent, matching a node with no manifest at all.
	f := newClientFixture(t, isolateStatus)
	f.start()
	sess := f.connect()

	marker := int64(4242)
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_ModelPullTrigger{ModelPullTrigger: &tunnelv1.ModelPullTrigger{
		Names: []string{"anything"},
	}}})
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: marker}}})

	frame := f.recv(sess)
	if pong := frame.GetPong(); pong == nil || pong.GetSentUnixMs() != marker {
		t.Fatalf("expected only a Pong, got %v: a nil ModelPuller must never send a report", frame)
	}
}

func TestControlModelPullReportsOnChangeOnly(t *testing.T) {
	puller := &fakeModelPuller{snapshot: []modelpullstatus.Status{{Name: "m1", State: modelpullstatus.StateUnspecified}}}
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateStatus(cfg)
		cfg.ModelPuller = puller
	})
	f.start()
	sess := f.connect()
	if f.recv(sess).GetModelPull() == nil {
		t.Fatal("no initial ModelPullReport right after connecting")
	}

	// Unchanged: the periodic poll must stay quiet, same proof technique as
	// expectNoStatus — a marker Ping's Pong must be the very next frame.
	f.advance(2*time.Second, 1)
	marker := int64(1)
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: marker}}})
	if pong := f.recv(sess).GetPong(); pong == nil || pong.GetSentUnixMs() != marker {
		t.Fatal("an unchanged model pull snapshot must not be reported on the periodic poll")
	}

	// Changed: the next poll must carry it.
	puller.setSnapshot([]modelpullstatus.Status{{Name: "m1", State: modelpullstatus.StateDownloading, BytesDownloaded: 512}})
	f.advance(2*time.Second, 1)
	report := f.recv(sess).GetModelPull()
	if report == nil {
		t.Fatal("a changed model pull snapshot must be reported on the next periodic poll")
	}
	if len(report.GetPulls()) != 1 || report.GetPulls()[0].GetBytesDownloaded() != 512 {
		t.Fatalf("report = %v, want bytes_downloaded = 512", report)
	}
}

// -----------------------------------------------------------------------
// ComfyUI Managed (STATUS.md's P2 ComfyUI Managed Docker deployment,
// subtask 2)
// -----------------------------------------------------------------------

// fakeComfyUIManager is a tunnel.ComfyUIManager test double, mirroring
// fakeModelPuller: what was requested (triggered) is decoupled from what
// Snapshot returns (set directly by the test), since the real Supervisor's
// state transitions are already covered by comfyuimanaged's own tests — this
// fixture only needs to prove the Control session dispatches and reports
// correctly.
type fakeComfyUIManager struct {
	mu                  sync.Mutex
	triggered           []comfyuimanagedstatus.Action
	customNodeTriggered []string
	snapshot            []comfyuimanagedstatus.Status
}

func (f *fakeComfyUIManager) Trigger(action comfyuimanagedstatus.Action) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.triggered = append(f.triggered, action)
}

func (f *fakeComfyUIManager) TriggerCustomNodeInstall(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.customNodeTriggered = append(f.customNodeTriggered, name)
}

func (f *fakeComfyUIManager) Snapshot() []comfyuimanagedstatus.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]comfyuimanagedstatus.Status(nil), f.snapshot...)
}

func (f *fakeComfyUIManager) setSnapshot(s []comfyuimanagedstatus.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshot = s
}

func (f *fakeComfyUIManager) triggeredCalls() []comfyuimanagedstatus.Action {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]comfyuimanagedstatus.Action(nil), f.triggered...)
}

func (f *fakeComfyUIManager) customNodeTriggeredCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.customNodeTriggered...)
}

func TestControlComfyUIManagedActionForwardsAndReportsImmediately(t *testing.T) {
	manager := &fakeComfyUIManager{snapshot: []comfyuimanagedstatus.Status{{ContainerName: "aiserveweave-comfyui", State: comfyuimanagedstatus.StatePending}}}
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateStatus(cfg)
		cfg.ComfyUIManaged = manager
	})
	f.start()
	sess := f.connect()

	// connect() only drains the RuntimeStatus report; the initial
	// ComfyUIManagedReport control.go sends right after it is still sitting
	// on the stream.
	initial := f.recv(sess).GetComfyuiManaged()
	if initial == nil {
		t.Fatal("no initial ComfyUIManagedReport right after connecting")
	}
	if len(initial.GetInstances()) != 1 || initial.GetInstances()[0].GetContainerName() != "aiserveweave-comfyui" {
		t.Fatalf("initial report = %v, want one instance named aiserveweave-comfyui", initial)
	}

	// Simulate what a real Supervisor.Trigger would have done to its own
	// Snapshot by the time the Control session reads it back.
	manager.setSnapshot([]comfyuimanagedstatus.Status{{ContainerName: "aiserveweave-comfyui", State: comfyuimanagedstatus.StateStarting}})
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_ComfyuiManagedAction{ComfyuiManagedAction: &tunnelv1.ComfyUIManagedAction{
		Action: tunnelv1.ComfyUIManagedActionType_COMFYUI_MANAGED_ACTION_START,
	}}})

	report := f.recv(sess).GetComfyuiManaged()
	if report == nil {
		t.Fatal("no ComfyUIManagedReport followed the action")
	}
	if len(report.GetInstances()) != 1 || report.GetInstances()[0].GetState() != tunnelv1.ComfyUIManagedState_COMFYUI_MANAGED_STATE_STARTING {
		t.Fatalf("report = %v, want one instance in STARTING", report)
	}

	calls := manager.triggeredCalls()
	if len(calls) != 1 || calls[0] != comfyuimanagedstatus.ActionStart {
		t.Fatalf("Trigger calls = %v, want exactly one ActionStart", calls)
	}
}

func TestControlComfyUIManagedCustomNodeInstallForwardsAndReportsImmediately(t *testing.T) {
	manager := &fakeComfyUIManager{snapshot: []comfyuimanagedstatus.Status{{ContainerName: "aiserveweave-comfyui", State: comfyuimanagedstatus.StateRunning}}}
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateStatus(cfg)
		cfg.ComfyUIManaged = manager
	})
	f.start()
	sess := f.connect()

	if f.recv(sess).GetComfyuiManaged() == nil {
		t.Fatal("no initial ComfyUIManagedReport right after connecting")
	}

	manager.setSnapshot([]comfyuimanagedstatus.Status{{
		ContainerName: "aiserveweave-comfyui",
		State:         comfyuimanagedstatus.StateRunning,
		CustomNodes:   []comfyuimanagedstatus.CustomNodeStatus{{Name: "my-node", Version: "v1"}},
	}})
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_ComfyuiManagedCustomNodeInstall{
		ComfyuiManagedCustomNodeInstall: &tunnelv1.ComfyUIManagedCustomNodeInstallTrigger{Name: "my-node"},
	}})

	report := f.recv(sess).GetComfyuiManaged()
	if report == nil {
		t.Fatal("no ComfyUIManagedReport followed the custom node install trigger")
	}
	if len(report.GetInstances()) != 1 || len(report.GetInstances()[0].GetCustomNodes()) != 1 ||
		report.GetInstances()[0].GetCustomNodes()[0].GetName() != "my-node" {
		t.Fatalf("report = %v, want one instance reporting custom node my-node", report)
	}

	calls := manager.customNodeTriggeredCalls()
	if len(calls) != 1 || calls[0] != "my-node" {
		t.Fatalf("TriggerCustomNodeInstall calls = %v, want exactly one call for my-node", calls)
	}
}

func TestControlComfyUIManagedActionNeverTouchesRealManagerWhenNil(t *testing.T) {
	// A nil ComfyUIManaged (the default when Managed mode is not configured)
	// must leave GatewayControl_ComfyuiManagedAction a harmless no-op: no
	// report is ever sent, matching a node with Managed mode disabled.
	f := newClientFixture(t, isolateStatus)
	f.start()
	sess := f.connect()

	marker := int64(4242)
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_ComfyuiManagedAction{ComfyuiManagedAction: &tunnelv1.ComfyUIManagedAction{
		Action: tunnelv1.ComfyUIManagedActionType_COMFYUI_MANAGED_ACTION_START,
	}}})
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: marker}}})

	frame := f.recv(sess)
	if pong := frame.GetPong(); pong == nil || pong.GetSentUnixMs() != marker {
		t.Fatalf("expected only a Pong, got %v: a nil ComfyUIManaged must never send a report", frame)
	}
}

func TestControlComfyUIManagedReportsOnChangeOnly(t *testing.T) {
	manager := &fakeComfyUIManager{snapshot: []comfyuimanagedstatus.Status{{ContainerName: "aiserveweave-comfyui", State: comfyuimanagedstatus.StatePending}}}
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateStatus(cfg)
		cfg.ComfyUIManaged = manager
	})
	f.start()
	sess := f.connect()
	if f.recv(sess).GetComfyuiManaged() == nil {
		t.Fatal("no initial ComfyUIManagedReport right after connecting")
	}

	// Unchanged: the periodic poll must stay quiet, same proof technique as
	// expectNoStatus — a marker Ping's Pong must be the very next frame.
	f.advance(2*time.Second, 1)
	marker := int64(1)
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: marker}}})
	if pong := f.recv(sess).GetPong(); pong == nil || pong.GetSentUnixMs() != marker {
		t.Fatal("an unchanged comfyui managed snapshot must not be reported on the periodic poll")
	}

	// Changed: the next poll must carry it.
	manager.setSnapshot([]comfyuimanagedstatus.Status{{ContainerName: "aiserveweave-comfyui", State: comfyuimanagedstatus.StateRunning}})
	f.advance(2*time.Second, 1)
	report := f.recv(sess).GetComfyuiManaged()
	if report == nil {
		t.Fatal("a changed comfyui managed snapshot must be reported on the next periodic poll")
	}
	if len(report.GetInstances()) != 1 || report.GetInstances()[0].GetState() != tunnelv1.ComfyUIManagedState_COMFYUI_MANAGED_STATE_RUNNING {
		t.Fatalf("report = %v, want one instance in RUNNING", report)
	}
}

// -----------------------------------------------------------------------
// CLI subscription quota
// -----------------------------------------------------------------------

// fakeCLIUsage is a tunnel.CLIUsageSource test double.
type fakeCLIUsage struct {
	mu       sync.Mutex
	accounts []cliusagestatus.Account
}

func (f *fakeCLIUsage) Snapshot() []cliusagestatus.Account {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cliusagestatus.Account(nil), f.accounts...)
}

func (f *fakeCLIUsage) set(accounts []cliusagestatus.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accounts = accounts
}

func TestControlCLIUsageReportsOnChangeOnly(t *testing.T) {
	usage := &fakeCLIUsage{accounts: []cliusagestatus.Account{{Kind: runtime.KindClaude, Status: "pending"}}}
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateStatus(cfg)
		cfg.CLIUsage = usage
	})
	f.start()
	sess := f.connect()
	initial := f.recv(sess).GetCliUsage()
	if initial == nil || len(initial.GetAccounts()) != 1 || initial.GetAccounts()[0].GetStatus() != "pending" {
		t.Fatalf("initial report = %v, want one pending account right after connecting", initial)
	}

	// Unchanged quota: the periodic poll stays quiet.
	f.advance(2*time.Second, 1)
	expectNoStatus(f, sess, 1)

	// Changed quota: the next poll carries it.
	usage.set([]cliusagestatus.Account{{Kind: runtime.KindClaude, Status: "ready", Windows: []cliusagestatus.Window{{Name: "five_hour", UsedPercent: 6}}}})
	f.advance(2*time.Second, 1)
	report := f.recv(sess).GetCliUsage()
	if report == nil || len(report.GetAccounts()) != 1 ||
		report.GetAccounts()[0].GetStatus() != "ready" ||
		report.GetAccounts()[0].GetWindows()[0].GetUsedPercent() != 6 {
		t.Fatalf("report = %v, want one ready account with a 6%% window", report)
	}
}

func TestControlCLIUsageNeverReportsWhenNilOrEmpty(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage tunnel.CLIUsageSource
	}{
		{"nil source", nil},
		{"no declared CLI", &fakeCLIUsage{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
				isolateStatus(cfg)
				cfg.CLIUsage = tc.usage
			})
			f.start()
			sess := f.connect()
			f.advance(2*time.Second, 1)
			expectNoStatus(f, sess, 1)
		})
	}
}

// -----------------------------------------------------------------------
// Agent upgrade (STATUS.md's P2 Agent auto-upgrade subtask 1)
// -----------------------------------------------------------------------

// agentUpgradeTrigger is one recorded fakeAgentUpgrader.Trigger call.
type agentUpgradeTrigger struct {
	action        agentupgradestatus.Action
	targetVersion string
}

// fakeAgentUpgrader is a tunnel.AgentUpgrader test double, mirroring
// fakeModelPuller: what was requested (triggered) is decoupled from what
// Status returns (set directly by the test), since the real Checker's
// behavior is already covered by agentupgrade's own tests — this fixture
// only needs to prove the Control session dispatches and reports correctly.
type fakeAgentUpgrader struct {
	mu        sync.Mutex
	triggered []agentUpgradeTrigger
	status    agentupgradestatus.Status
}

func (f *fakeAgentUpgrader) Trigger(action agentupgradestatus.Action, targetVersion string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.triggered = append(f.triggered, agentUpgradeTrigger{action: action, targetVersion: targetVersion})
}

func (f *fakeAgentUpgrader) Status() agentupgradestatus.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeAgentUpgrader) setStatus(st agentupgradestatus.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = st
}

func (f *fakeAgentUpgrader) triggeredCalls() []agentUpgradeTrigger {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentUpgradeTrigger(nil), f.triggered...)
}

func TestControlAgentUpgradeActionForwardsAndReportsImmediately(t *testing.T) {
	upgrader := &fakeAgentUpgrader{status: agentupgradestatus.Status{CurrentVersion: "v1.0.0", State: agentupgradestatus.StateIdle}}
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateStatus(cfg)
		cfg.AgentUpgrader = upgrader
	})
	f.start()
	sess := f.connect()

	// connect() only drains the RuntimeStatus report; the initial
	// AgentUpgradeReport control.go sends right after it is still sitting
	// on the stream.
	initial := f.recv(sess).GetAgentUpgrade()
	if initial == nil {
		t.Fatal("no initial AgentUpgradeReport right after connecting")
	}
	if initial.GetCurrentVersion() != "v1.0.0" {
		t.Fatalf("initial report = %v, want current_version v1.0.0", initial)
	}

	// Simulate what a real Checker.Trigger would have done to its own
	// Status by the time the Control session reads it back.
	upgrader.setStatus(agentupgradestatus.Status{CurrentVersion: "v1.0.0", State: agentupgradestatus.StateFailed, Reason: agentupgradestatus.ReasonUnknownVersion})
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_AgentUpgradeAction{AgentUpgradeAction: &tunnelv1.AgentUpgradeAction{
		Action:        tunnelv1.AgentUpgradeActionType_AGENT_UPGRADE_ACTION_UPGRADE,
		TargetVersion: "v9.9.9",
	}}})

	report := f.recv(sess).GetAgentUpgrade()
	if report == nil {
		t.Fatal("no AgentUpgradeReport followed the action")
	}
	if report.GetState() != tunnelv1.AgentUpgradeState_AGENT_UPGRADE_STATE_FAILED ||
		report.GetReason() != tunnelv1.AgentUpgradeFailureReason_AGENT_UPGRADE_FAILURE_REASON_UNKNOWN_VERSION {
		t.Fatalf("report = %v, want FAILED/UNKNOWN_VERSION", report)
	}

	calls := upgrader.triggeredCalls()
	if len(calls) != 1 || calls[0].action != agentupgradestatus.ActionUpgrade || calls[0].targetVersion != "v9.9.9" {
		t.Fatalf("Trigger calls = %v, want exactly one ActionUpgrade for v9.9.9", calls)
	}
}

func TestControlAgentUpgradeActionNeverTouchesRealUpgraderWhenNil(t *testing.T) {
	// A nil AgentUpgrader (the default when no manifest is configured) must
	// leave GatewayControl_AgentUpgradeAction a harmless no-op: no report is
	// ever sent, matching a node with no upgrade manifest at all.
	f := newClientFixture(t, isolateStatus)
	f.start()
	sess := f.connect()

	marker := int64(4242)
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_AgentUpgradeAction{AgentUpgradeAction: &tunnelv1.AgentUpgradeAction{
		Action: tunnelv1.AgentUpgradeActionType_AGENT_UPGRADE_ACTION_CHECK,
	}}})
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: marker}}})

	frame := f.recv(sess)
	if pong := frame.GetPong(); pong == nil || pong.GetSentUnixMs() != marker {
		t.Fatalf("expected only a Pong, got %v: a nil AgentUpgrader must never send a report", frame)
	}
}

func TestControlAgentUpgradeReportsOnChangeOnly(t *testing.T) {
	upgrader := &fakeAgentUpgrader{status: agentupgradestatus.Status{CurrentVersion: "v1.0.0", State: agentupgradestatus.StateIdle}}
	f := newClientFixture(t, func(cfg *tunnel.ClientConfig) {
		isolateStatus(cfg)
		cfg.AgentUpgrader = upgrader
	})
	f.start()
	sess := f.connect()
	if f.recv(sess).GetAgentUpgrade() == nil {
		t.Fatal("no initial AgentUpgradeReport right after connecting")
	}

	// Unchanged: the periodic poll must stay quiet, same proof technique as
	// expectNoStatus — a marker Ping's Pong must be the very next frame.
	f.advance(2*time.Second, 1)
	marker := int64(1)
	f.send(sess, &tunnelv1.GatewayControl{Body: &tunnelv1.GatewayControl_Ping{Ping: &tunnelv1.Ping{SentUnixMs: marker}}})
	if pong := f.recv(sess).GetPong(); pong == nil || pong.GetSentUnixMs() != marker {
		t.Fatal("an unchanged agent upgrade status must not be reported on the periodic poll")
	}

	// Changed: the next poll must carry it.
	upgrader.setStatus(agentupgradestatus.Status{CurrentVersion: "v1.0.0", State: agentupgradestatus.StateFailed, Reason: agentupgradestatus.ReasonNotImplemented})
	f.advance(2*time.Second, 1)
	report := f.recv(sess).GetAgentUpgrade()
	if report == nil {
		t.Fatal("a changed agent upgrade status must be reported on the next periodic poll")
	}
	if report.GetState() != tunnelv1.AgentUpgradeState_AGENT_UPGRADE_STATE_FAILED {
		t.Fatalf("report = %v, want FAILED", report)
	}
}
