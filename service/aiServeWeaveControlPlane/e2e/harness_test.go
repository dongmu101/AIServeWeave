// Package e2e_test drives the control plane end to end: a real go-zero HTTP
// server, real routing and middleware, real JWT sessions, and the Gateway's
// real verification client on the other side.
//
// The one substitution is the database, which is the in-memory store. That
// keeps the repository's rule that a default `go test ./...` needs no external
// service, while still exercising everything between an HTTP request and the
// store interface — the layers where an authorization mistake would actually
// live. The gorm implementation is verified separately against a real engine.
//
// e2e_test 包端到端地驱动控制面：真实的 go-zero HTTP 服务、真实的路由与中间件、真实的
// JWT 会话，以及另一侧 Gateway 真实的校验客户端。
//
// 唯一被替换的是数据库，换成了内存 store。这既守住了仓库那条「默认的 go test ./... 不
// 需要任何外部服务」的规则，又照样覆盖了从 HTTP 请求到 store 接口之间的全部层次——授权
// 错误真正会藏身的地方。gorm 实现另有针对真实引擎的验证。
package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/rest"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/comfyuimanagedrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/config"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/fleet"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/handler"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/modelpullrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/session"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/signupcode"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/memstore"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/token"
)

// TestMain deliberately does not assert on goroutine counts, unlike every
// other package in this repository. go-zero's runtime starts process-wide
// background goroutines (its log writer, its stat reporter) that outlive any
// individual test by design, so the check would report a leak that is not one.
// The packages that own this service's own concurrency keep the assertion.
//
// 与本仓库其他每个包不同，TestMain 刻意不断言协程数量。go-zero 的运行时会启动进程级的
// 后台协程（它的日志写入器、统计上报器），这些协程按设计就会比任何单个测试活得更久，
// 因此该检查会报出一个并不存在的泄漏。持有本服务自身并发逻辑的那些包保留了这项断言。
func TestMain(m *testing.M) {
	logx.Disable()
	os.Exit(m.Run())
}

const (
	bootstrapToken = "bootstrap-token-that-is-long-enough-for-validation"
	internalToken  = "internal-token-that-is-long-enough-for-validation"
	accessSecret   = "access-secret-that-is-long-enough-for-validation"
	ownerPassword  = "correct-horse-battery"
	gatewayToken   = "gateway-token-that-is-long-enough-for-validation"
	// modelPullToken authenticates the control plane to a stand-in
	// -model-pull-addr listener (STATUS.md's P2 model distribution subtask
	// two), distinct from gatewayToken the way the two listeners' own
	// tokens must never be shared in a real deployment.
	//
	// modelPullToken 用于控制面向替身 -model-pull-addr 监听器（STATUS.md
	// 的 P2 模型分发子任务二）表明身份，与 gatewayToken 分开——与真实部署中
	// 两个监听器的 token 绝不能共用一致。
	modelPullToken = "model-pull-token-that-is-long-enough-for-validation"
	// comfyUIManagedToken authenticates the control plane to a stand-in
	// -comfyui-managed-addr listener (STATUS.md's P2 ComfyUI Managed Docker
	// deployment subtask two), distinct from the other tokens for the same
	// reason modelPullToken is.
	//
	// comfyUIManagedToken 用于控制面向替身 -comfyui-managed-addr 监听器
	// （STATUS.md 的 P2 ComfyUI Managed Docker 部署子任务二）表明身份，与
	// 其他 token 分开，理由与 modelPullToken 相同。
	comfyUIManagedToken = "comfyui-managed-token-that-is-long-enough-for-validation"
)

// harness is one running control plane and the client calls a test makes
// against it.
//
// harness 是一个正在运行的控制面，以及测试对它发起的各种客户端调用。
type harness struct {
	t           *testing.T
	base        string
	store       *memstore.Store
	sessions    session.Store
	revocations *memoryRevocations
	svcCtx      *svc.ServiceContext
	server      *rest.Server
}

type memoryRevocations struct {
	mu         sync.Mutex
	generation int64
	changed    chan struct{}
}

func newMemoryRevocations() *memoryRevocations {
	return &memoryRevocations{changed: make(chan struct{})}
}

// Invalidate advances the in-memory notification generation.
//
// Invalidate 推进内存通知 generation。
func (m *memoryRevocations) Invalidate(context.Context, string) {
	m.invalidate()
}

// InvalidateAll advances the same global in-memory generation.
//
// InvalidateAll 推进同一份全局内存 generation。
func (m *memoryRevocations) InvalidateAll(context.Context) {
	m.invalidate()
}

func (m *memoryRevocations) invalidate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generation++
	close(m.changed)
	m.changed = make(chan struct{})
}

// WatchGeneration waits for a changed generation or a bounded heartbeat.
//
// WatchGeneration 等待 generation 变化或有界心跳结束。
func (m *memoryRevocations) WatchGeneration(ctx context.Context, after int64, wait time.Duration) (int64, error) {
	m.mu.Lock()
	generation := m.generation
	changed := m.changed
	m.mu.Unlock()
	if generation != after {
		return generation, nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-changed:
	case <-timer.C:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation, nil
}

func (m *memoryRevocations) current() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

// newHarness starts a control plane on a free port and tears it down with the
// test.
//
// newHarness 在一个空闲端口上启动控制面，并随测试一并拆除。
func newHarness(t *testing.T) *harness {
	return newHarnessWith(t, nil)
}

// newHarnessWith starts a control plane whose Gateway read path points at the
// given endpoints. Passing none leaves the fleet unconfigured, which is the
// ordinary deployment and the one every other test here runs against.
//
// newHarnessWith 启动一个控制面，其 Gateway 读取路径指向给定的 endpoint。不传则机群
// 未配置，那是常态部署，也是这里其他每个测试所面对的那种。
func newHarnessWith(t *testing.T, gateways []string) *harness {
	return newHarnessWithSessions(t, gateways, nil)
}

// newHarnessWithSessions starts a harness over a supplied session store. It
// lets multi-replica tests model the shared Redis used in production.
//
// newHarnessWithSessions 基于指定会话存储启动测试夹具，让多副本测试可以模拟生产环境
// 共享的 Redis。
func newHarnessWithSessions(t *testing.T, gateways []string, sessions session.Store) *harness {
	return buildHarness(t, harnessOpts{gateways: gateways, sessions: sessions})
}

// newHarnessWithModelPull starts a harness whose model-pull forwarding
// (STATUS.md's P2 model distribution subtask two) points at the given
// -model-pull-addr endpoints. Passing none leaves it unconfigured, the
// ordinary case every other test here runs against.
//
// newHarnessWithModelPull 启动一个控制面，其模型拉取转发（STATUS.md 的 P2
// 模型分发子任务二）指向给定的 -model-pull-addr endpoint。不传则未配置，
// 那是这里其他每个测试所面对的常态。
func newHarnessWithModelPull(t *testing.T, modelPullGateways []string) *harness {
	return buildHarness(t, harnessOpts{modelPullGateways: modelPullGateways})
}

// newHarnessWithComfyUIManaged starts a harness whose ComfyUI Managed
// forwarding (STATUS.md's P2 ComfyUI Managed Docker deployment subtask two)
// points at the given -comfyui-managed-addr endpoints. Passing none leaves
// it unconfigured, the ordinary case every other test here runs against.
//
// newHarnessWithComfyUIManaged 启动一个控制面，其 ComfyUI Managed 转发
// （STATUS.md 的 P2 ComfyUI Managed Docker 部署子任务二）指向给定的
// -comfyui-managed-addr endpoint。不传则未配置，那是这里其他每个测试所面对
// 的常态。
func newHarnessWithComfyUIManaged(t *testing.T, comfyUIManagedGateways []string) *harness {
	return buildHarness(t, harnessOpts{comfyUIManagedGateways: comfyUIManagedGateways})
}

// harnessOpts is buildHarness's configuration. It exists so the several
// newHarness* convenience constructors above can each set only the one
// thing their tests care about, without every combination needing its own
// named function.
//
// harnessOpts 是 buildHarness 的配置。它的存在是为了让上面几个 newHarness*
// 便捷构造函数各自只设置自己测试关心的那一项，而不必为每种组合都各写一个
// 具名函数。
type harnessOpts struct {
	accountSales           bool
	gateways               []string
	modelPullGateways      []string
	comfyUIManagedGateways []string
	sessions               session.Store
	// ezfp turns billing on with 易支付 as its only provider.
	//
	// ezfp 以易支付为唯一服务商开启计费。
	ezfp *logic.EzfpConfig
	// brevoURL points saved Brevo settings at a fake Brevo. Platform email
	// is always on, as in production; nothing is saved until a test does.
	//
	// brevoURL 让已保存的 Brevo 设置指向假 Brevo。平台邮件与生产环境一样始终开启；测试保存
	// 之前没有任何设置。
	brevoURL string
}

func buildHarness(t *testing.T, opts harnessOpts) *harness {
	t.Helper()

	port := freePort(t)
	cfg := config.Config{
		RestConf: rest.RestConf{
			ServiceConf: service.ServiceConf{
				Name: "controlplane-e2e",
				Log:  logx.LogConf{Mode: "console", Level: "severe"},
			},
			Host: "127.0.0.1",
			Port: port,
		},
		Auth:           config.AuthConf{AccessSecret: accessSecret, AccessExpire: time.Hour},
		InternalToken:  internalToken,
		BootstrapToken: bootstrapToken,
	}
	if len(opts.gateways) > 0 {
		cfg.Fleet = config.FleetConf{
			Gateways:     opts.gateways,
			GatewayToken: gatewayToken,
			Timeout:      2 * time.Second,
		}
	}
	if len(opts.modelPullGateways) > 0 {
		cfg.ModelPull = config.ModelPullConf{
			Gateways:     opts.modelPullGateways,
			GatewayToken: modelPullToken,
			Timeout:      2 * time.Second,
		}
	}
	if len(opts.comfyUIManagedGateways) > 0 {
		cfg.ComfyUIManaged = config.ComfyUIManagedConf{
			Gateways:     opts.comfyUIManagedGateways,
			GatewayToken: comfyUIManagedToken,
			Timeout:      2 * time.Second,
		}
	}

	cfg.AccountSales.Enabled = opts.accountSales
	if opts.ezfp != nil {
		cfg.Billing.Enabled, cfg.Billing.Ezfp.Enabled, cfg.Billing.RefundWindowDays = true, true, 30
	}

	st := memstore.New()
	clock := runtime.NewSystemClock()
	sessions := opts.sessions
	if sessions == nil {
		sessions = session.NewMemory(clock)
	}
	revocations := newMemoryRevocations()
	issuer, err := token.NewIssuer(accessSecret, time.Hour, clock)
	if err != nil {
		t.Fatalf("NewIssuer: %v", err)
	}
	modelPullRouter := modelpullrouter.New(modelpullrouter.Config{
		Gateways: opts.modelPullGateways,
		Token:    modelPullToken,
		Timeout:  2 * time.Second,
	})
	comfyUIManagedRouter := comfyuimanagedrouter.New(comfyuimanagedrouter.Config{
		Gateways: opts.comfyUIManagedGateways,
		Token:    comfyUIManagedToken,
		Timeout:  2 * time.Second,
	})
	logicOpts := []logic.Option{logic.WithInvalidator(revocations), logic.WithSessions(sessions)}
	if opts.accountSales {
		logicOpts = append(logicOpts, logic.WithAccountSales())
	}
	if opts.ezfp != nil {
		logicOpts = append(logicOpts, logic.WithBilling(logic.BillingConfig{Ezfp: opts.ezfp, RefundWindowDays: 30}))
	}
	emailSecrets, err := logic.NewProviderSecrets(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatalf("NewProviderSecrets: %v", err)
	}
	logicOpts = append(logicOpts, logic.WithEmail(logic.EmailConfig{Secrets: emailSecrets, Codes: signupcode.NewMemory(clock), BrevoBaseURL: opts.brevoURL}))
	if modelPullRouter != nil {
		logicOpts = append(logicOpts, logic.WithModelPullRouter(modelPullRouter))
	}
	if comfyUIManagedRouter != nil {
		logicOpts = append(logicOpts, logic.WithComfyUIManagedRouter(comfyUIManagedRouter))
	}
	// The ServiceContext is built field by field rather than through
	// NewServiceContext, which would dial a database. Everything the handlers
	// touch is real; only what sits behind the store interface is not.
	//
	// ServiceContext 是逐字段构造的，而不是走 NewServiceContext——后者会去连数据库。
	// handler 触及的一切都是真实的；只有 store 接口背后那部分不是。
	svcCtx := &svc.ServiceContext{
		Config:      cfg,
		Logic:       logic.New(st, clock, logicOpts...),
		Issuer:      issuer,
		Revocations: revocations,
		Sessions:    sessions,
		Fleet: fleet.New(fleet.Config{
			Gateways: opts.gateways,
			Token:    gatewayToken,
			Timeout:  2 * time.Second,
		}),
		ModelPullRouter:      modelPullRouter,
		ComfyUIManagedRouter: comfyUIManagedRouter,
	}

	server, err := rest.NewServer(cfg.RestConf)
	if err != nil {
		t.Fatalf("rest.NewServer: %v", err)
	}
	handler.RegisterHandlers(server, svcCtx)

	go server.Start()
	t.Cleanup(server.Stop)

	h := &harness{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port), store: st, sessions: sessions, revocations: revocations, svcCtx: svcCtx, server: server}
	h.waitReady()
	return h
}

// freePort asks the kernel for an unused port and gives it back, which is the
// least bad way to pick one: go-zero's server takes a port number rather than
// a listener, so it cannot be handed a bound socket.
//
// freePort 向内核要一个未被占用的端口再还回去，这是挑端口的诸多办法里最不糟的一个：
// go-zero 的 server 接收的是端口号而不是 listener，因此没法把一个已绑定的 socket 交给它。
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserving a port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("releasing the reserved port: %v", err)
	}
	return port
}

// waitReady blocks until the server accepts connections.
//
// waitReady 阻塞直到服务开始接受连接。
func (h *harness) waitReady() {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", h.base[len("http://"):], 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("the control plane did not start listening: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// call performs one HTTP request and decodes the response into out when out is
// not nil. It returns the status code.
//
// call 发起一次 HTTP 请求，out 非 nil 时把响应解码进去。它返回状态码。
func (h *harness) call(method, path, bearer string, body, out any) int {
	h.t.Helper()

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("encoding the request: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, h.base+path, reader)
	if err != nil {
		h.t.Fatalf("building the request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	if out != nil && resp.StatusCode < 300 {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			h.t.Fatalf("decoding the response of %s %s: %v", method, path, err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	return resp.StatusCode
}
