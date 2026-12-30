package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/collab"
	"AIServeWeave/common/metrics"
	"AIServeWeave/common/nodeid"
	"AIServeWeave/common/objectstore"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliagent"
	"AIServeWeave/service/aiServeWeaveAgent/tunnel"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
	"AIServeWeave/service/aiServeWeaveGateway/controlplaneclient"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"
)

// collabWorld is a control plane, Gateway replicas and Agent nodes, joined
// the way a deployment joins them: HTTP with the shared secret on one side,
// mutual TLS tunnels on the other. Files are on local disk.
type collabWorld struct {
	t       *testing.T
	h       *harness
	session string
	owner   store.StudioOwner
	pki     *collabPKI
	files   objectstore.Backend
	dir     string
	gates   []*collabGateway
	usage   collabUsage
}

type collabGateway struct {
	addr  string
	front *httpapi.Server
	http  *httptest.Server
	grpc  *grpc.Server
	srv   *tunnelserver.Server
	once  sync.Once
}

// stop is a restart's first half: running turns say how they ended, then the
// tunnels go down.
func (g *collabGateway) stop() {
	g.once.Do(func() {
		g.http.CloseClientConnections()
		g.front.Close()
		g.http.Close()
		g.grpc.Stop()
	})
}

type collabUsage struct {
	mu      sync.Mutex
	records []httpapi.UsageRecord
}

func (u *collabUsage) PushUsageRecords(_ context.Context, records []httpapi.UsageRecord) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.records = append(u.records, records...)
	return nil
}

func newCollabWorld(t *testing.T, gateways int) *collabWorld {
	t.Helper()
	h := newHarness(t)
	created, session := bootstrap(h, "Acme", "collab-owner@example.com")
	dir := t.TempDir()
	files, err := objectstore.NewLocal(objectstore.LocalConfig{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	w := &collabWorld{t: t, h: h, session: session, owner: store.StudioOwner{TenantID: created.Tenant.ID, UserID: created.Owner.ID}, pki: newCollabPKI(t), files: files, dir: dir}
	// Nodes serve tenants only once an operator shares them.
	operator := bootstrapPlatformOperator(h, "collab-operator@example.com")
	for _, node := range []string{"node-a", "node-b"} {
		if got := h.call(http.MethodPut, "/operator/v1/node-access/"+node, operator, map[string]any{"mode": "shared", "tenants": []string{}}, nil); got != http.StatusOK {
			t.Fatalf("sharing %s: %d", node, got)
		}
	}
	for range gateways {
		w.gateway("")
	}
	return w
}

func (w *collabWorld) gateway(addr string) *collabGateway {
	t := w.t
	t.Helper()
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("gw-%d", len(w.gates))
	quiet := slog.New(slog.DiscardHandler)
	logger := quiet
	if testing.Verbose() {
		logger = slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	}
	srv, err := tunnelserver.New(tunnelserver.Config{ReplicaID: id, Logger: quiet, SlotHint: &tunnelv1.SlotHint{MinSlots: 2, MaxSlots: 4, BulkSlots: 2}})
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer(grpc.Creds(credentials.NewTLS(w.pki.server())))
	tunnelv1.RegisterTunnelServer(gs, srv)
	go func() { _ = gs.Serve(lis) }()

	store, err := controlplaneclient.NewStudioClient(controlplaneclient.StudioClientConfig{Endpoint: w.h.base, Token: internalToken})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := controlplaneclient.NewFilesClient(controlplaneclient.JobsClientConfig{Endpoint: w.h.base, Token: internalToken})
	if err != nil {
		t.Fatal(err)
	}
	front := httpapi.New(scheduler.New(srv, scheduler.Config{Logger: quiet}), httpapi.Config{
		StudioSessions: gatewayVerifier(w.h, newSteppableClock()), StudioStore: store, StudioFlows: store, StudioCollab: store, StudioReplicaID: id,
		ArtifactStorage: w.files, FileRegistry: registry, UsageLedgerClient: &w.usage, UsageLedgerFlushInterval: 20 * time.Millisecond, Clock: &fastClock{Clock: runtime.NewSystemClock(), start: time.Now()}, Logger: logger,
	})
	g := &collabGateway{addr: lis.Addr().String(), front: front, http: httptest.NewServer(front), grpc: gs, srv: srv}
	w.gates = append(w.gates, g)
	t.Cleanup(g.stop)
	return g
}

// node connects an Agent holding one backend to every Gateway there is.
func (w *collabWorld) node(id string, cfg runtime.Config, factory runtime.Factory, client *http.Client) {
	t := w.t
	t.Helper()
	deps := runtime.Dependencies{HTTPClient: client, Clock: runtime.NewSystemClock(), Logger: slog.New(slog.DiscardHandler), Metrics: metrics.New()}
	registry := runtime.NewRegistry()
	if err := registry.Register(cfg.Kind, factory); err != nil {
		t.Fatal(err)
	}
	manager := runtime.NewManager(registry, deps)
	ctx, cancel := context.WithCancel(context.Background())
	if err := manager.Add(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	connector, err := tunnel.NewGRPCRegistryConnector("127.0.0.1:1", w.pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	cert, key, ca := w.pki.node(t.TempDir(), id)
	identities, err := tunnel.NewIdentityManager(tunnel.IdentityConfig{NodeID: id, RegistryEndpoint: "127.0.0.1:1", CertFile: cert, KeyFile: key, CAFile: ca, AgentVersion: "e2e", Logger: deps.Logger}, connector)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	dispatcher, err := tunnel.NewDispatcher(tunnel.DispatchConfig{Manager: manager, NodeID: id, Logger: deps.Logger})
	if err != nil {
		t.Fatal(err)
	}
	var seeds []string
	for _, g := range w.gates {
		seeds = append(seeds, g.addr)
	}
	tunnels, err := tunnel.NewManager(tunnel.ManagerConfig{
		Client:        tunnel.ClientConfig{NodeID: id, AgentVersion: "e2e", Manager: manager, Handler: dispatcher, Logger: deps.Logger},
		SeedEndpoints: seeds, Identities: identities, Logger: deps.Logger})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = tunnels.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		shutdown, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		_ = manager.Close(shutdown)
	})
	for _, g := range w.gates {
		w.ready(g, id)
	}
}

func (w *collabWorld) ready(g *collabGateway, node string) {
	w.t.Helper()
	w.eventually("node "+node+" on "+g.addr, func() bool {
		info, ok := g.srv.Node(node)
		return ok && info.Live && len(info.Runtimes) > 0 && info.IdleSlots[tunnelv1.SlotClass_SLOT_CLASS_INFERENCE] > 0
	})
}

func (w *collabWorld) eventually(what string, ok func() bool) {
	w.t.Helper()
	for end := time.Now().Add(90 * time.Second); !ok(); time.Sleep(30 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (w *collabWorld) request(g *collabGateway, method, path, contentType string, body io.Reader) (int, []byte) {
	w.t.Helper()
	req, err := http.NewRequest(method, g.http.URL+"/studio/v1/collab"+path, body)
	if err != nil {
		w.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+w.session)
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	return resp.StatusCode, raw
}

// roomView is the part of the public room this test looks at.
type roomView struct {
	Room struct {
		ID         string            `json:"id"`
		Status     collab.RoomStatus `json:"status"`
		Reason     string            `json:"reason"`
		TokensUsed int64             `json:"tokens_used"`
	} `json:"room"`
	Members []struct{ Name, Status, Error string } `json:"members"`
	Tasks   []collab.Task                          `json:"tasks"`
}

func (w *collabWorld) post(g *collabGateway, path string, body any, want int) roomView {
	w.t.Helper()
	raw, _ := json.Marshal(body)
	status, raw := w.request(g, http.MethodPost, path, "application/json", bytes.NewReader(raw))
	if status != want {
		w.t.Fatalf("POST %s = %d %s, want %d", path, status, raw, want)
	}
	var out roomView
	decodeInto(w.t, raw, &out)
	return out
}

func (w *collabWorld) room(g *collabGateway, id string) roomView {
	w.t.Helper()
	status, raw := w.request(g, http.MethodGet, "/rooms/"+id, "", nil)
	if status != http.StatusOK {
		w.t.Fatalf("GET room = %d %s", status, raw)
	}
	for _, private := range []string{"node_id", "runtime_id", "placements", "tenant_id", "node-a"} {
		if bytes.Contains(raw, []byte(private)) {
			w.t.Errorf("the public room names %s: %s", private, raw)
		}
	}
	var out roomView
	decodeInto(w.t, raw, &out)
	return out
}

func (w *collabWorld) events(g *collabGateway, id string) []collab.Event {
	w.t.Helper()
	status, raw := w.request(g, http.MethodGet, "/rooms/"+id+"/events", "", nil)
	if status != http.StatusOK {
		w.t.Fatalf("events = %d %s", status, raw)
	}
	var line collab.Timeline
	decodeInto(w.t, raw, &line)
	return line.Events
}

func (w *collabWorld) upload(g *collabGateway, room, query, name string, data []byte, want int) {
	w.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, _ := form.CreateFormFile("file", name)
	_, _ = part.Write(data)
	_ = form.Close()
	if status, raw := w.request(g, http.MethodPost, "/rooms/"+room+"/files?"+query, form.FormDataContentType(), &body); status != want {
		w.t.Fatalf("upload = %d %s, want %d", status, raw, want)
	}
}

func (w *collabWorld) storedFiles() (n int) {
	w.t.Helper()
	if err := filepath.WalkDir(w.dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func memberModels(models ...string) []map[string]string {
	out := make([]map[string]string, 0, len(models))
	for _, m := range models {
		out = append(out, map[string]string{"name": strings.TrimSuffix(strings.TrimPrefix(m, "m-"), "-agent"), "role": "you are " + m, "model": m})
	}
	return out
}

// sandbox is an AgentRunner whose "CLI" is a Go function: everything around
// the container is real, the container is not.
type sandbox struct {
	runtime.Runtime // nil: nothing of it is used beyond the methods below
	model           string
	play            func(ctx context.Context, req runtime.AgentRunRequest, inbox map[string]string) played

	mu      sync.Mutex
	inbox   map[string]map[string]string // by room and member
	outbox  map[string]string
	runs    []runtime.AgentRunRequest
	deleted []string
}

// played is what a scripted turn does. files are attached under their action.
type played struct {
	text    string
	actions []collab.Action
	files   map[string]string
	err     error
}

func attach(to, name, kind, content string) (collab.Action, map[string]string) {
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])
	return collab.Action{Type: collab.ActionAttach, To: to, File: &collab.File{ID: hash[:20], Name: name, Kind: kind, Size: int64(len(content)), SHA256: hash}}, map[string]string{hash[:20]: content}
}

func (s *sandbox) factory(runtime.Config, runtime.Dependencies) (runtime.Runtime, error) {
	s.inbox, s.outbox = map[string]map[string]string{}, map[string]string{}
	return s, nil
}

func (s *sandbox) Descriptor() runtime.Descriptor {
	return runtime.Descriptor{ID: "agent", Kind: runtime.KindOllama, BaseURL: "http://127.0.0.1:1", MaxConcurrent: 4}
}
func (s *sandbox) Probe(context.Context) (runtime.ProbeResult, error) {
	return runtime.ProbeResult{Kind: runtime.KindOllama, IdentityVerified: true, ProbedAt: time.Now()}, nil
}
func (s *sandbox) Health(context.Context) (runtime.HealthReport, error) {
	return runtime.HealthReport{State: runtime.StateHealthy, CheckedAt: time.Now()}, nil
}
func (s *sandbox) Discover(context.Context) (runtime.Discovery, error) {
	caps := runtime.CapabilitySet{runtime.CapabilityAgentRun: {Capability: runtime.CapabilityAgentRun, Level: runtime.SupportSupported, Source: runtime.SourceEndpoint},
		runtime.CapabilityChat: {Capability: runtime.CapabilityChat, Level: runtime.SupportSupported, Source: runtime.SourceEndpoint}}
	return runtime.Discovery{Models: []runtime.Model{{ID: s.model, Capabilities: caps}}, Capabilities: caps, DiscoveredAt: time.Now()}, nil
}
func (s *sandbox) Close() error { return nil }

func (s *sandbox) RunAgent(ctx context.Context, req runtime.AgentRunRequest) (runtime.Stream[runtime.AgentEvent], error) {
	s.mu.Lock()
	s.runs = append(s.runs, req)
	inbox := s.inbox[req.RoomID+req.Member]
	s.mu.Unlock()
	out := &playedStream{ctx: ctx, events: make(chan runtime.AgentEvent, 64), end: make(chan error, 1)}
	go func() {
		out.events <- runtime.AgentEvent{Text: "working\n"}
		p := s.play(ctx, req, inbox)
		s.mu.Lock()
		for id, content := range p.files {
			s.outbox[id] = content
		}
		s.mu.Unlock()
		out.events <- runtime.AgentEvent{Text: p.text}
		for i := range p.actions {
			out.events <- runtime.AgentEvent{Action: &p.actions[i]}
		}
		out.events <- runtime.AgentEvent{Usage: &runtime.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}}
		if p.err == nil {
			out.events <- runtime.AgentEvent{Done: true}
			p.err = io.EOF
		}
		out.end <- p.err
		close(out.events)
	}()
	return out, nil
}

type playedStream struct {
	ctx    context.Context
	events chan runtime.AgentEvent
	end    chan error
}

func (s *playedStream) Recv() (runtime.AgentEvent, error) {
	if e, ok := <-s.events; ok {
		return e, nil
	}
	err := <-s.end
	s.end <- err
	return runtime.AgentEvent{}, err
}
func (s *playedStream) Committed() bool { return true }
func (s *playedStream) Close() error    { return nil }

func (s *sandbox) PutAgentFile(_ context.Context, ref runtime.AgentFileRef, body io.Reader) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(b)
	if int64(len(b)) != ref.Size || hex.EncodeToString(sum[:]) != ref.SHA256 {
		return fmt.Errorf("file %s arrived changed", ref.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inbox[ref.RoomID+ref.Member] == nil {
		s.inbox[ref.RoomID+ref.Member] = map[string]string{}
	}
	s.inbox[ref.RoomID+ref.Member][ref.Name] = string(b)
	return nil
}

func (s *sandbox) OpenAgentFile(_ context.Context, ref runtime.AgentFileRef) (runtime.Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	content, ok := s.outbox[ref.Name]
	if !ok {
		return runtime.Artifact{}, fmt.Errorf("no file %s", ref.Name)
	}
	return runtime.Artifact{Size: int64(len(content)), Body: io.NopCloser(strings.NewReader(content))}, nil
}

func (s *sandbox) DeleteAgentWorkspaces(_ context.Context, room string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, room)
	return nil
}

func (s *sandbox) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.runs)
}

func (w *collabWorld) sandbox(node, model string, play func(ctx context.Context, req runtime.AgentRunRequest, inbox map[string]string) played) *sandbox {
	s := &sandbox{model: model, play: play}
	w.node(node, runtime.Config{ID: "agent", Kind: runtime.KindOllama, BaseURL: "http://127.0.0.1:1", MaxConcurrent: 4}, s.factory, http.DefaultClient)
	return s
}

// TestCollabRoomAcrossNodes runs a room to its end: dev writes code and hands
// over, test on another node gets the code and the report and sends the work
// back, dev fixes it, test accepts it, and dev reviews.
func TestCollabRoomAcrossNodes(t *testing.T) {
	w := newCollabWorld(t, 2)
	devTurns, testTurns := 0, 0
	dev := w.sandbox("node-a", "m-dev", func(_ context.Context, req runtime.AgentRunRequest, inbox map[string]string) played {
		devTurns++
		code, files := attach("", fmt.Sprintf("%040d.bundle", devTurns), collab.FileSnapshot, fmt.Sprintf("bundle %d", devTurns))
		switch devTurns {
		case 1:
			if !strings.Contains(fmt.Sprint(inbox), "the brief") {
				return played{err: fmt.Errorf("no brief in %v", inbox)}
			}
			report, more := attach("test", "report.md", collab.FileAttachment, "how to test")
			for k, v := range more {
				files[k] = v
			}
			lost, _ := attach("test", "lost.txt", collab.FileAttachment, "never written")
			return played{text: "first version", files: files, actions: []collab.Action{
				{Type: collab.ActionAddTask, Title: "加法", To: "dev"}, {Type: collab.ActionTake, Task: -1}, report, lost,
				{Type: collab.ActionHandoff, Task: -1, To: "test", Text: "run the tests"}, code}}
		case 2:
			if !strings.Contains(req.Prompt, "it returns 3") {
				return played{err: fmt.Errorf("the reason did not arrive: %s", req.Prompt)}
			}
			return played{text: "fixed", files: files, actions: []collab.Action{{Type: collab.ActionHandoff, Task: 1, To: "test", Text: "again"}, code}}
		}
		return played{text: "reviewed"}
	})
	test := w.sandbox("node-b", "m-test", func(_ context.Context, req runtime.AgentRunRequest, inbox map[string]string) played {
		testTurns++
		if inbox["code~dev.bundle"] != fmt.Sprintf("bundle %d", testTurns) || !strings.Contains(fmt.Sprint(inbox), "how to test") {
			return played{err: fmt.Errorf("inbox %v", inbox)}
		}
		if testTurns == 1 {
			return played{actions: []collab.Action{{Type: collab.ActionHandoff, Task: 1, To: "dev", Text: "it returns 3"}}}
		}
		return played{actions: []collab.Action{{Type: collab.ActionDone, Task: 1, Text: "passes"}}}
	})

	g0, g1 := w.gates[0], w.gates[1]
	if status, raw := w.request(g0, http.MethodGet, "/models", "", nil); status != 200 || !bytes.Contains(raw, []byte("m-dev")) || !bytes.Contains(raw, []byte("m-test")) {
		t.Fatalf("models = %d %s", status, raw)
	}
	w.post(g0, "/rooms", map[string]any{"name": "x", "goal": "x", "members": memberModels("m-dev", "m-none")}, http.StatusBadRequest)
	// The brief is handed over before anyone starts.
	id := w.post(g0, "/rooms", map[string]any{"name": "加法", "goal": "写加法", "hold": true, "members": memberModels("m-dev", "m-test")}, http.StatusCreated).Room.ID
	w.upload(g1, id, "to=dev", "brief.txt", []byte("the brief"), http.StatusCreated)
	stream := w.watch(g1, id)
	w.post(g1, "/rooms/"+id+"/resume", map[string]any{}, http.StatusOK)

	w.eventually("the room to finish", func() bool {
		v := w.room(g0, id)
		if v.Room.Status == collab.RoomWaiting {
			t.Fatalf("the room stopped: %+v\n%+v", v, w.events(g0, id))
		}
		return v.Room.Status == collab.RoomDone
	})
	v := w.room(g0, id)
	if len(v.Tasks) != 1 || v.Tasks[0].Status != collab.TaskDone || v.Tasks[0].Result != "passes" || v.Room.TokensUsed != 5*15 {
		t.Errorf("room = %+v", v)
	}
	if dev.count() != 3 || test.count() != 2 {
		t.Errorf("turns: dev %d test %d", dev.count(), test.count())
	}
	var file *collab.File
	refused := ""
	for _, e := range w.events(g1, id) {
		if e.File != nil && e.File.Name == "report.md" {
			file = e.File
		}
		if e.Kind == collab.EventRejected {
			refused += e.Text
		}
	}
	if file == nil || !strings.HasPrefix(file.ID, collab.PrefixFile) || !strings.Contains(refused, "could not be read") {
		t.Fatalf("file %+v, refused %q", file, refused)
	}
	if status, raw := w.request(g1, http.MethodGet, "/rooms/"+id+"/files/"+file.ID+"?name=report.md", "", nil); status != 200 || string(raw) != "how to test" {
		t.Errorf("download = %d %q", status, raw)
	}
	w.eventually("the page to hear the end", func() bool { return strings.Contains(stream(), `"status":"done"`) })
	if s := stream(); !strings.Contains(s, "event: room") || !strings.Contains(s, "event: events") {
		t.Errorf("stream = %s", s)
	}
	w.eventually("usage", func() bool { w.usage.mu.Lock(); defer w.usage.mu.Unlock(); return len(w.usage.records) == 5 })
	for _, u := range w.usage.records {
		if u.TenantID != w.owner.TenantID || u.Endpoint != httpapi.UsageEndpointCollab {
			t.Errorf("usage %+v", u)
		}
	}
	// Two snapshots of dev's: the older one is no longer anybody's and waits
	// for the retention sweep, so it is not counted out here.
	if n := w.storedFiles(); n != 4 {
		t.Errorf("%d files stored, want the brief, the report and two snapshots", n)
	}
	if status, _ := w.request(g0, http.MethodDelete, "/rooms/"+id, "", nil); status != http.StatusNoContent {
		t.Errorf("delete = %d", status)
	}
	if status, _ := w.request(g1, http.MethodGet, "/rooms/"+id+"/files/"+file.ID, "", nil); status != http.StatusNotFound {
		t.Errorf("a deleted room's file = %d", status)
	}
}

// fastClock runs the Gateway's own waits twenty times faster: lease renewals,
// claim polls and the sweep of deleted rooms.
type fastClock struct {
	runtime.Clock
	start time.Time
}

const clockRate = 20

func (c *fastClock) Now() time.Time { return c.start.Add(clockRate * time.Since(c.start)) }
func (c *fastClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	return c.Clock.NewTimer(d / clockRate)
}

// watch opens a room's stream and returns what it has said so far.
func (w *collabWorld) watch(g *collabGateway, id string) func() string {
	w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, g.http.URL+"/studio/v1/collab/rooms/"+id+"/stream", nil)
	req.Header.Set("Authorization", "Bearer "+w.session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		cancel()
		w.t.Fatalf("stream = %v %v", resp, err)
	}
	var mu sync.Mutex
	var said strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		for lines := bufio.NewScanner(resp.Body); lines.Scan(); {
			mu.Lock()
			said.WriteString(lines.Text() + "\n")
			mu.Unlock()
		}
	}()
	w.t.Cleanup(func() { cancel(); resp.Body.Close(); <-done })
	return func() string { mu.Lock(); defer mu.Unlock(); return said.String() }
}

// runningOn returns the Gateway running a room's only turn, and the others.
func (w *collabWorld) runningOn(room string) (on *collabGateway, others []*collabGateway) {
	w.t.Helper()
	w.eventually("the turn to start", func() bool {
		st, err := w.h.svcCtx.Logic.GetCollabRoom(context.Background(), w.owner, room)
		if err != nil {
			w.t.Fatal(err)
		}
		for i, g := range w.gates {
			if len(st.Turns) == 1 && st.Turns[0].Started && strings.HasPrefix(st.Turns[0].ReplicaID, fmt.Sprintf("gw-%d#", i)) {
				on = g
			}
		}
		return on != nil
	})
	for _, g := range w.gates {
		if g != on {
			others = append(others, g)
		}
	}
	return on, others
}

// TestCollabGatewayRestart restarts the Gateway that runs a turn. The turn is
// interrupted and not run again by itself, other rooms go on through the
// remaining Gateway, and the user starts it over. A stop asked of one Gateway
// reaches a turn on another, and a deleted room's workspaces are removed.
func TestCollabGatewayRestart(t *testing.T) {
	w := newCollabWorld(t, 2)
	hang := make(chan struct{}, 8)
	dev := w.sandbox("node-a", "m-dev", func(ctx context.Context, req runtime.AgentRunRequest, _ map[string]string) played {
		if strings.Contains(req.Prompt, "hang") {
			select {
			case hang <- struct{}{}:
				<-ctx.Done()
				return played{err: ctx.Err()}
			default:
			}
		}
		return played{actions: []collab.Action{{Type: collab.ActionAddTask, Title: "一", To: "dev"}, {Type: collab.ActionDone, Task: -1, Text: "ok"}}}
	})
	w.sandbox("node-b", "m-test", func(context.Context, runtime.AgentRunRequest, map[string]string) played { return played{text: "fine"} })
	create := func(g *collabGateway, goal string) string {
		return w.post(g, "/rooms", map[string]any{"name": goal, "goal": goal, "members": memberModels("m-dev", "m-test")}, http.StatusCreated).Room.ID
	}
	status := func(g *collabGateway, id string, want collab.RoomStatus) {
		t.Helper()
		w.eventually(string(want), func() bool { return w.room(g, id).Room.Status == want })
	}

	id := create(w.gates[0], "hang")
	on, others := w.runningOn(id)
	addr := on.addr
	stream := w.watch(on, id)
	w.eventually("the turn's text", func() bool { return strings.Contains(stream(), "event: text") && strings.Contains(stream(), "working") })
	on.stop()
	left := others[0]
	status(left, id, collab.RoomWaiting)
	if v := w.room(left, id); v.Members[0].Status != "stopped" || v.Members[0].Error != "interrupted" {
		t.Errorf("after the restart: %+v", v)
	}
	status(left, create(left, "go on"), collab.RoomDone)
	if n := dev.count(); n != 2 {
		t.Errorf("dev ran %d turns, want the interrupted one and the other room's", n)
	}
	back := w.gateway(addr)
	w.ready(back, "node-a")

	hang = make(chan struct{}) // unbuffered with no reader: nothing hangs now
	w.post(back, "/rooms/"+id+"/members/retry", map[string]any{"member": "dev"}, http.StatusOK)
	status(back, id, collab.RoomDone)

	hang = make(chan struct{}, 1)
	stopped := create(left, "hang again")
	on, _ = w.runningOn(stopped)
	other := back
	if on == back {
		other = left
	}
	w.post(other, "/rooms/"+stopped+"/pause", map[string]any{"stop": true}, http.StatusOK)
	w.eventually("the turn to stop", func() bool { return w.room(other, stopped).Members[0].Error == "canceled" })
	if status, _ := w.request(other, http.MethodDelete, "/rooms/"+stopped, "", nil); status != http.StatusNoContent {
		t.Fatalf("delete = %d", status)
	}
	w.eventually("the workspace to be removed", func() bool {
		dev.mu.Lock()
		defer dev.mu.Unlock()
		return slices.Contains(dev.deleted, stopped)
	})
	w.eventually("the room to be forgotten", func() bool {
		rooms, err := w.h.svcCtx.Logic.DeletedCollabRooms(context.Background(), "")
		return err == nil && len(rooms) == 0
	})
}

// collabPKI signs the certificates both ends of the tunnel check.
type collabPKI struct {
	t     *testing.T
	key   *ecdsa.PrivateKey
	cert  *x509.Certificate
	caPEM []byte
}

func newCollabPKI(t *testing.T) *collabPKI {
	t.Helper()
	p := &collabPKI{t: t}
	p.key, p.cert, _ = p.sign(&x509.Certificate{Subject: pkix.Name{CommonName: "e2e CA"}, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, BasicConstraintsValid: true, IsCA: true})
	p.caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.cert.Raw})
	return p
}

func (p *collabPKI) sign(tmpl *x509.Certificate) (*ecdsa.PrivateKey, *x509.Certificate, tls.Certificate) {
	p.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		p.t.Fatal(err)
	}
	tmpl.SerialNumber = big.NewInt(time.Now().UnixNano())
	tmpl.NotBefore, tmpl.NotAfter = time.Now().Add(-time.Minute), time.Now().Add(24*time.Hour)
	parent, signer := p.cert, p.key
	if parent == nil {
		parent, signer = tmpl, key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
	if err != nil {
		p.t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		p.t.Fatal(err)
	}
	return key, cert, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}
}

func (p *collabPKI) server() *tls.Config {
	_, _, cert := p.sign(&x509.Certificate{Subject: pkix.Name{CommonName: "gateway"}, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	pool := x509.NewCertPool()
	pool.AddCert(p.cert)
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
}

func (p *collabPKI) node(dir, id string) (certFile, keyFile, caFile string) {
	p.t.Helper()
	key, cert, _ := p.sign(&x509.Certificate{Subject: pkix.Name{CommonName: id}, URIs: []*url.URL{nodeid.URI(id)},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		p.t.Fatal(err)
	}
	certFile, keyFile, caFile = filepath.Join(dir, "node.crt"), filepath.Join(dir, "node.key"), filepath.Join(dir, "ca.crt")
	for path, data := range map[string][]byte{certFile: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}),
		keyFile: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), caFile: p.caPEM} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
	return certFile, keyFile, caFile
}

// scriptedUpstream answers a node's Claude CLI with the next step: a command
// to run, a tool to call, or the end of the turn.
type scriptedUpstream struct {
	mu    sync.Mutex
	steps []upstreamStep
	seen  string
}

type upstreamStep struct {
	tool  string
	input map[string]any
}

func shell(command string) upstreamStep {
	return upstreamStep{"Bash", map[string]any{"command": command, "description": "work"}}
}
func act(name string, input map[string]any) upstreamStep {
	return upstreamStep{"mcp__collab__" + name, input}
}

func (m *scriptedUpstream) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	m.mu.Lock()
	m.seen += string(body) + "\n"
	step := upstreamStep{}
	if len(m.steps) > 0 {
		step, m.steps = m.steps[0], m.steps[1:]
	}
	id := len(m.seen)
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(kind string, fields map[string]any) {
		fields["type"] = kind
		b, _ := json.Marshal(fields)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
	}
	event("message_start", map[string]any{"message": map[string]any{"id": fmt.Sprintf("msg_%d", id), "type": "message", "role": "assistant", "model": "m",
		"content": []any{}, "stop_reason": nil, "usage": map[string]int{"input_tokens": 10, "output_tokens": 1}}})
	stop := "end_turn"
	if step.tool == "" {
		event("content_block_start", map[string]any{"index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		event("content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "text_delta", "text": "finished"}})
	} else {
		stop = "tool_use"
		input, _ := json.Marshal(step.input)
		event("content_block_start", map[string]any{"index": 0, "content_block": map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", id), "name": step.tool, "input": map[string]any{}}})
		event("content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)}})
	}
	event("content_block_stop", map[string]any{"index": 0})
	event("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop}, "usage": map[string]int{"output_tokens": 5}})
	event("message_stop", map[string]any{})
}

// TestLiveCollabContainers is TestCollabRoomAcrossNodes with real containers
// and the real Claude CLI on both nodes, talking to a scripted upstream: the
// code really is a git bundle that the other member merges and runs. It needs
// Docker and AISW_CLAUDE_COLLAB_IMAGE.
func TestLiveCollabContainers(t *testing.T) {
	image := os.Getenv("AISW_CLAUDE_COLLAB_IMAGE")
	if os.Getenv("AISW_CLAUDE_COLLAB_TEST") != "1" || image == "" {
		t.Skip("set AISW_CLAUDE_COLLAB_TEST=1 and AISW_CLAUDE_COLLAB_IMAGE to run")
	}
	w := newCollabWorld(t, 1)
	upstream := func(node, model string, steps ...upstreamStep) *scriptedUpstream {
		m := &scriptedUpstream{steps: steps}
		srv := httptest.NewTLSServer(m)
		t.Cleanup(srv.Close)
		w.node(node, runtime.Config{ID: "agent", Kind: runtime.KindClaudeCodeAgent, BaseURL: srv.URL, APIKey: "fixture", Models: []string{model}, AgentImage: image, AgentCollab: true, MaxConcurrent: 2}, cliagent.New, srv.Client())
		return m
	}
	end := upstreamStep{}
	dev := upstream("node-a", "m-dev",
		act("add_task", map[string]any{"title": "写加法", "to": "dev"}), act("take", map[string]any{"task": -1}),
		shell("cat /workspace/inbox/*brief.txt && echo 'module.exports=(a,b)=>a-b' > add.js && git add . && git commit -qm 'add'"),
		shell("echo 'run: node test.js' > /workspace/report.md"), act("attach", map[string]any{"path": "/workspace/report.md", "to": "test"}),
		act("handoff", map[string]any{"task": -1, "to": "test", "text": "请测试"}), end,
		shell("cat add.js && echo 'module.exports=(a,b)=>a+b' > add.js && git commit -qam 'fix'"), act("handoff", map[string]any{"task": 1, "to": "test", "text": "已修复"}), end)
	run := "git merge -q --no-edit dev/main && echo \"if(require('./add.js')(1,2)!==3){console.log('TEST-'+'FAILS');process.exit(1)}console.log('TEST-'+'PASSES')\" > /tmp/test.js && cp /tmp/test.js test.js && node test.js; rm -f test.js"
	test := upstream("node-b", "m-test",
		shell("cat /workspace/inbox/*report.md; "+run), act("handoff", map[string]any{"task": 1, "to": "dev", "text": "1+2 不等于 3"}), end,
		shell(run), act("done", map[string]any{"task": 1, "text": "通过"}), end)
	g := w.gates[0]
	id := w.post(g, "/rooms", map[string]any{"name": "加法", "goal": "写加法", "hold": true, "members": memberModels("m-dev-agent", "m-test-agent")}, http.StatusCreated).Room.ID
	t.Cleanup(func() {
		for _, node := range []string{"node-a", "node-b"} {
			_ = g.srv.Runtime(node, "agent").DeleteAgentWorkspaces(context.Background(), id)
		}
	})
	w.upload(g, id, "to=dev", "brief.txt", []byte("BRIEF-TEXT"), http.StatusCreated)
	w.post(g, "/rooms/"+id+"/resume", map[string]any{}, http.StatusOK)
	w.eventually("the room to finish", func() bool {
		v := w.room(g, id)
		if v.Room.Status == collab.RoomWaiting {
			t.Fatalf("the room stopped: %+v\n%+v", v, w.events(g, id))
		}
		return v.Room.Status == collab.RoomDone
	})
	if !strings.Contains(dev.seen, "BRIEF-TEXT") {
		t.Error("dev did not see the brief")
	}
	for _, want := range []string{"run: node test.js", "TEST-FAILS", "TEST-PASSES"} {
		if !strings.Contains(test.seen, want) {
			t.Errorf("test did not see %q; events %+v", want, w.events(g, id))
		}
	}
}
