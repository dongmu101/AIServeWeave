// Command aiserveweave-gateway runs the data-plane gateway: it terminates the
// OpenAI-compatible API, schedules each request onto a node through the
// tunnel, and authenticates callers with a static API key list.
//
// Both sides are implemented: this binary listens for Agents over mutually
// authenticated TLS and tracks what each connected node can serve, and it
// binds an HTTP listener serving GET /v1/models, POST /v1/chat/completions
// (streaming and non-streaming) and POST /v1/embeddings, dispatching through
// a scheduler.Scheduler over that same tunnel state. The same listener also
// serves GET /docs (a vendored Swagger UI) and GET /openapi.yaml, unauthenticated,
// describing every route this binary and the operator listener expose.
package main

import (
	"github.com/redis/go-redis/v9"

	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/flaghelp"
	"AIServeWeave/common/localdiscovery"
	"AIServeWeave/common/metrics"
	"AIServeWeave/common/objectstore"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/adminapi"
	"AIServeWeave/service/aiServeWeaveGateway/agentdist"
	"AIServeWeave/service/aiServeWeaveGateway/comfyuimanagedapi"
	"AIServeWeave/service/aiServeWeaveGateway/controlplaneclient"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/jobqueue"
	"AIServeWeave/service/aiServeWeaveGateway/messagesession"
	"AIServeWeave/service/aiServeWeaveGateway/modelpullapi"
	"AIServeWeave/service/aiServeWeaveGateway/moderation"
	"AIServeWeave/service/aiServeWeaveGateway/ratelimit"
	"AIServeWeave/service/aiServeWeaveGateway/registryclient"
	"AIServeWeave/service/aiServeWeaveGateway/remoteprovidersapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler/rediscooldown"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler/redissessionpin"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"
	"AIServeWeave/service/aiServeWeaveGateway/waitqueue"
)

// drainGrace is how long connected Agents are given to finish in-flight
// requests when this replica shuts down. It is generous on purpose: cutting a
// request short to shut down a second sooner trades a user's answer for
// nothing.
const drainGrace = 30 * time.Second

// readHeaderTimeout and idleTimeout bound the two phases of a connection that
// carry no request work: sending headers, and sitting idle between requests
// on keep-alive. Without them a client that trickles headers or never closes
// its connection holds a goroutine and a file descriptor indefinitely. The
// response itself is bounded per write by httpapi's WriteStallTimeout rather
// than by http.Server.WriteTimeout, which would cut off long streams.
//
// readHeaderTimeout 与 idleTimeout 限定连接上不承担请求工作的两个阶段：发送请求头，
// 以及 keep-alive 时请求之间的空闲。没有它们，一个缓慢发送请求头或从不关闭连接的
// 客户端会无限期占着一个协程和一个文件描述符。响应本身由 httpapi 的
// WriteStallTimeout 按次写出加以限定，而不是 http.Server.WriteTimeout——后者会切断
// 长时间的流。
const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
)

// newHTTPServer returns an http.Server for handler with this binary's
// connection timeouts.
//
// newHTTPServer 返回一个带有本程序连接超时设置的 http.Server。
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}
}

// version is stamped at build time via -ldflags="-X main.version=...", see
// the root Dockerfile and scripts/build-release.sh; "dev" is what a plain
// `go build` produces.
//
// version 在构建时通过 -ldflags="-X main.version=..." 注入，见根 Dockerfile 与
// scripts/build-release.sh；直接 `go build` 得到的就是 "dev"。
var version = "dev"

func main() {
	if err := run(); err != nil {
		os.Stderr.WriteString("gateway: " + err.Error() + "\n")
		os.Exit(1)
	}
}

func run() error {
	section := flaghelp.Sections(flag.CommandLine)
	section("HTTP API and authentication / 服务入口与认证")
	addr := flag.String("addr", ":8080", "address the HTTP API listener binds")
	apiKeys := flag.String("api-keys", "",
		"comma-separated API keys the HTTP API accepts as a Bearer token, used only when -control-plane-addr is empty; empty disables authentication (local use only)")
	controlPlaneAddr := flag.String("control-plane-addr", "",
		"control plane base URL for API key verification, e.g. http://127.0.0.1:8090; empty falls back to -api-keys")
	controlPlaneToken := flag.String("control-plane-token", "",
		"token presented to the control plane's internal endpoint; must match its InternalToken. Prefer AISW_CONTROL_PLANE_TOKEN over this flag, which is visible in a process listing")
	keyCacheTTL := flag.Duration("key-cache-ttl", controlplaneclient.DefaultCacheTTL,
		"how long a verified API key is trusted while revocation watching is healthy; also bounds the documented commit-before-notification crash window")
	studio := flag.Bool("studio", false,
		"mount the Studio API (/studio/v1), authenticated by Console session tokens; requires -control-plane-addr")
	showVersion := flag.Bool("version", false, "print the version and exit")

	section("Agent tunnels and Registry / 节点隧道与注册")
	tunnelAddr := flag.String("tunnel-addr", "", "address the tunnel listener binds, e.g. :8443; empty disables the tunnel")
	certFile := flag.String("tls-cert", "", "PEM certificate this replica presents to Agents")
	keyFile := flag.String("tls-key", "", "PEM private key for -tls-cert")
	clientCAFile := flag.String("client-ca", "", "PEM CA bundle that node certificates must chain to")
	requestDelta := flag.Bool("tunnel-request-delta", true,
		"send a conversation request to an Agent as its differences from the previous turn; the Agent holds recent requests in memory for up to 10 minutes for this")
	replicaID := flag.String("replica-id", "", "identity announced to Agents; defaults to the hostname")
	registryAddr := flag.String("registry-addr", "", "Registry GatewayDirectory endpoint, host:port; empty leaves the roster to be set manually via SetRoster")
	registryCA := flag.String("registry-ca", "", "PEM CA bundle verifying the Registry's server certificate")
	registryJoinTokenFile := flag.String("registry-join-token-file", "",
		"path to the shared secret GatewayDirectory.Join presents to the Registry (STATUS.md's S03); empty omits it, which only works when the Registry has no -gateway-token-file configured")
	advertiseAddr := flag.String("tunnel-advertise-addr", "", "address Agents should dial to reach this replica's tunnel listener; defaults to -tunnel-addr, which is wrong once NAT or a load balancer sits in front of it")

	section("Tenant and chat queues / 租户入口与对话排队")
	moderationConfig := flag.String("moderation-config", "", "optional conversation moderation YAML (default: built-in enforcement)")
	redisAddr := flag.String("redis-addr", "",
		"Redis host:port shared by every replica, for moderation counters, fleet-wide rate limiting, Messages continuations and the chat and workflow queues; empty enforces rate limits per replica (admitting the configured allowance once per replica) and leaves both queues unavailable")
	tenantQueueMaxWait := flag.Duration("tenant-queue-max-wait", ratelimit.DefaultTenantWait,
		"maximum wait for tenant concurrency at the Gateway entrance; zero rejects at once")
	tenantQueueMaxWaiters := flag.Int("tenant-queue-max-waiters", ratelimit.DefaultTenantWaiters,
		"maximum concurrency waiters per tenant on this replica (128 across tenants); zero disables waiting")
	chatQueueMaxWait := flag.Duration(chatQueueMaxWaitFlag, defaultChatQueueMaxWait,
		"maximum wait for a new Chat Completions, Responses or Messages request when every candidate is busy; defaults to 180s with -redis-addr and zero otherwise; zero disables queueing; continuations and rate-limited candidates never wait")
	chatQueueRetryInterval := flag.Duration("chat-queue-retry-interval", waitqueue.DefaultRetryInterval,
		"how often a queued chat request polls the queue, at least 50ms; ignored when -chat-queue-max-wait is zero")
	chatQueueMaxWaiters := flag.Int("chat-queue-max-waiters", waitqueue.DefaultMaxWaiters,
		"maximum chat requests waiting at once across the whole cluster, at most 1024; one beyond this gets the 429 immediately; ignored when -chat-queue-max-wait is zero")
	chatQueueHeadWindow := flag.Int("chat-queue-head-window", waitqueue.DefaultHeadWindow,
		"how many requests at the head of each model's chat queue may re-run a dispatch pass at once; ignored when -chat-queue-max-wait is zero")
	chatQueueName := flag.String("chat-queue-name", "aisw-chat",
		"name isolating this deployment's chat wait queue in a shared Redis; every replica of one fleet must use the same name")
	modelUnavailableWait := flag.Duration("model-unavailable-wait", 0,
		"how long a Messages, Chat Completions or Responses request waits for a model whose node left within the last 2 minutes (typically an Agent reconnecting) to come back, before answering a retryable 503 model_unavailable instead of 404 model_not_found; zero uses scheduler's built-in default (15s), negative answers 503 at once without waiting")

	section("Circuit breakers and quota / 熔断与额度")
	breakerFailureThreshold := flag.Int("breaker-failure-threshold", 0,
		"consecutive breaker-qualifying failures (connection/timeout/upstream errors only) before a candidate node trips open; zero uses scheduler's built-in default (5), which is unvalidated against real traffic as of P10 — see docs/acceptance/p10-breaker-calibration-2026-09-13")
	breakerBaseCooldown := flag.Duration("breaker-base-cooldown", 0,
		"initial cooldown a tripped breaker stays open before its next probe attempt; zero uses scheduler's built-in default (5s)")
	breakerMaxCooldown := flag.Duration("breaker-max-cooldown", 0,
		"cap on cooldown growth after repeated trips (doubles per trip until this cap); zero uses scheduler's built-in default (2m)")
	rateLimitCooldown := flag.Duration("rate-limit-cooldown", 0,
		"how long a candidate that answered rate_limited without a reset time is skipped; a reported reset time (CLI subscription window, provider Retry-After) is used instead when present; zero uses scheduler's built-in default (30s)")
	maxRateLimitCooldown := flag.Duration("max-rate-limit-cooldown", 0,
		"cap on how long one rate_limited answer sets a candidate aside, however far away its reported reset is; zero uses scheduler's built-in default (1h); a CLI account whose Agent-reported quota still shows the window spent is extended in steps of this size up to the reset, and released early once a later quota report shows it back")
	quotaLowPercent := flag.Float64("quota-low-percent", 0,
		"used percentage of any applicable window at which a CLI subscription account (Claude Code, Codex) is tried after accounts with more quota left, from the quota each Agent reports; a window whose remaining share of quota still covers its remaining share of time until the reset is not counted as low; an account at 100% of a window that has not reset is always tried last; zero uses scheduler's built-in default (90), negative turns the low tier off; accounts are only reordered, never skipped")
	quotaExpiringPercent := flag.Float64("quota-expiring-percent", 0,
		"share of a quota window's length, counted back from its reset, within which a CLI subscription account still holding quota it would not use at an even pace is tried before the others, since that quota is lost at the reset; only while its node has an idle slot and no other applicable window is being used well ahead of its pace; zero uses scheduler's built-in default (10), negative turns the expiring tier off; accounts are only reordered, never skipped")
	sharedCooldownInterval := flag.Duration("shared-cooldown-interval", scheduler.DefaultSharedCooldownInterval,
		"with -redis-addr, how often this replica pulls the rate-limit cooldowns every replica shares, so an account one replica learns is spent is skipped by all; this replica's own cooldowns are written at once; zero keeps cooldowns per replica")

	section("Scheduling and model routes / 调度与模型路由")
	sessionPinTTL := flag.Duration("session-pin-ttl", scheduler.DefaultSessionPinTTL,
		"with -session-affinity, how long a conversation keeps preferring the node and account that last served it after its last request; a conversation that moved (its first choice ran out of quota or cooled down) stays where it moved instead of returning when the first choice recovers; shared through -redis-addr when set, otherwise per replica")
	sessionAffinity := flag.Bool("session-affinity", true,
		"keep requests that name a conversation (X-Session-Id / Codex session_id / X-Claude-Code-Session-Id header, prompt_cache_key, Anthropic metadata.user_id) on the same node and runtime so its upstream prompt cache is reused; idle capacity, cooldowns and the breaker still take precedence")
	schedulerPolicy := flag.String("scheduler-policy", string(scheduler.PolicyLeastLoad),
		"how candidates inside one routing target are ordered for inference requests: least_load (most idle slots first, the default), power_of_two (better of two random picks, spreads load across replicas reading the same stale heartbeat), or prefix_hash (requests sharing a prompt prefix go to the same node so its prompt/prefix cache is reused); priority and weight still apply first, and workflows always use least_load")
	schedulerPrefixBytes := flag.Int("scheduler-prefix-bytes", 0,
		"with -scheduler-policy=prefix_hash, how many bytes of a chat request's leading messages (up to and including the first user message) are fingerprinted; zero uses scheduler's built-in default (4096)")
	routeSource := flag.String("route-source", "file", "model route source: file or controlplane")
	routeStateFile := flag.String("route-state-file", "", "durable last-good route snapshot; required in controlplane mode")
	routeSyncInterval := flag.Duration("route-sync-interval", 30*time.Second, "managed route polling interval")
	modelRoutes := flag.String("model-routes", "",
		"comma-separated files or directories of routing tables mapping logical model names onto deployments; empty passes model ids through unchanged")

	section("Workflow queue / 工作流排队")
	workflowQueueMaxWait := flag.Duration("workflow-queue-max-wait", 0,
		"turns on the durable Redis workflow queue (requires -redis-addr): JSON workflow runs and ComfyUI image generations are admitted to a cluster-wide asynq queue and dispatched by any replica's workers when a node has capacity, waiting at most this long before failing with queue_timeout; zero disables queueing, which fails a submission at once when every node is busy (the default)")
	workflowQueueRetryInterval := flag.Duration("workflow-queue-retry-interval", time.Second,
		"how often a worker holding a queued workflow re-polls candidates; ignored when -workflow-queue-max-wait is zero")
	workflowQueueMaxWaiters := flag.Int("workflow-queue-max-waiters", jobqueueDefaultMaxLength,
		"maximum workflow jobs admitted to the queue across the whole cluster; one beyond this is answered 429 queue_full; ignored when -workflow-queue-max-wait is zero")
	workflowQueueConcurrency := flag.Int("workflow-queue-concurrency", 8,
		"how many queued workflow tasks this replica's workers hold at once; a worker re-polls a held task for up to 10s before handing it back; ignored when -workflow-queue-max-wait is zero")
	workflowQueueName := flag.String("workflow-queue-name", "aisw-workflow",
		"name isolating this deployment's workflow queue in a shared Redis; every replica of one fleet must use the same name")

	section("Workflow templates and images / 工作流模板与生图")
	workflowSource := flag.String("workflow-source", "file", "workflow template source: file or controlplane")
	workflowStateFile := flag.String("workflow-state-file", "", "durable last-good workflow template bundle; required in controlplane mode")
	workflowSyncInterval := flag.Duration("workflow-sync-interval", 30*time.Second, "managed workflow template polling interval")
	workflowTemplates := flag.String("workflow-templates", "",
		"comma-separated files or directories of ComfyUI workflow template manifests; empty registers none, and every workflow submit then 404s")
	imagesWorkflowID := flag.String("images-workflow-id", "",
		"registered workflow template id POST /v1/images/generations binds a caller's prompt onto (STATUS.md's P2); empty disables the endpoint (404). The template must declare a required string input named \"prompt\" and at least one output typed \"image\", checked at startup; optional \"width\"/\"height\" integer inputs let a caller's size parameter through")
	imagesGenerationTimeout := flag.Duration("images-generation-timeout", 0,
		"bound on POST /v1/images/generations' whole synchronous submit-to-terminal wait; zero uses httpapi.DefaultImagesGenerationTimeout (120s)")
	allowedUploadExtensions := flag.String("workflow-upload-allowed-extensions", "",
		"comma-separated, dot-prefixed file extensions a workflow InputFile upload may use (STATUS.md's P04); empty uses httpapi.DefaultAllowedUploadExtensions, there is no way to disable the check")

	section("Artifact storage / 产物存储")
	artifactStorageKind := flag.String("artifact-storage", "",
		"generated artifact storage backend (STATUS.md's P04): local, s3, webdav, or empty to disable byte persistence — artifacts then remain pull-only from the node that produced them, today's pre-P04 behavior")
	artifactStorageLocalDir := flag.String("artifact-storage-local-dir", "", "directory for -artifact-storage=local")
	artifactStorageS3Endpoint := flag.String("artifact-storage-s3-endpoint", "",
		"custom endpoint for -artifact-storage=s3, e.g. a MinIO/Ceph RGW/NAS S3 gateway URL; empty targets AWS itself")
	artifactStorageS3Region := flag.String("artifact-storage-s3-region", "",
		"region for -artifact-storage=s3; most non-AWS S3-compatible servers ignore this but the SDK requires some value to sign with")
	artifactStorageS3Bucket := flag.String("artifact-storage-s3-bucket", "", "bucket for -artifact-storage=s3")
	artifactStorageS3Prefix := flag.String("artifact-storage-s3-prefix", "", "key prefix for -artifact-storage=s3, so one bucket can be shared across purposes or environments")
	artifactStorageS3PathStyle := flag.Bool("artifact-storage-s3-path-style", false,
		"use path-style addressing for -artifact-storage=s3; required by most non-AWS S3-compatible servers (MinIO, Ceph RGW)")
	artifactStorageS3AccessKeyIDFile := flag.String("artifact-storage-s3-access-key-id-file", "", "path to a file holding the S3 access key id for -artifact-storage=s3; when empty, read from AISW_ARTIFACT_STORAGE_S3_ACCESS_KEY_ID")
	artifactStorageS3SecretAccessKeyFile := flag.String("artifact-storage-s3-secret-access-key-file", "", "path to a file holding the S3 secret access key for -artifact-storage=s3; when empty, read from AISW_ARTIFACT_STORAGE_S3_SECRET_ACCESS_KEY")
	artifactStorageWebDAVURL := flag.String("artifact-storage-webdav-url", "",
		"WebDAV server root for -artifact-storage=webdav, e.g. https://nas.example.internal/webdav — the protocol most home/office NAS boxes expose even without an S3 gateway")
	artifactStorageWebDAVDir := flag.String("artifact-storage-webdav-dir", "", "path prefix under -artifact-storage-webdav-url, so one WebDAV share can be split across purposes or environments")
	artifactStorageWebDAVUsernameFile := flag.String("artifact-storage-webdav-username-file", "", "path to a file holding the WebDAV username for -artifact-storage=webdav; when empty, read from AISW_ARTIFACT_STORAGE_WEBDAV_USERNAME")
	artifactStorageWebDAVPasswordFile := flag.String("artifact-storage-webdav-password-file", "", "path to a file holding the WebDAV password for -artifact-storage=webdav; when empty, read from AISW_ARTIFACT_STORAGE_WEBDAV_PASSWORD")

	section("Copy and retention / 产物复制与保留")
	artifactCopyTimeout := flag.Duration("artifact-copy-timeout", 0,
		"bound on one artifact's node-to-storage byte copy; zero uses httpapi.DefaultArtifactCopyTimeout, sized for moving real file bytes rather than a JSON round trip")
	artifactCleanupInterval := flag.Duration("artifact-cleanup-interval", 0,
		"how often the artifact and file retention sweeps run (STATUS.md's P04); zero uses httpapi.DefaultArtifactCleanupInterval. Only runs when a control plane is configured (-control-plane-addr), the same as job persistence")
	artifactRetention := flag.Duration("artifact-retention", 0,
		"how long a persisted \"output\" artifact is kept before the cleanup sweep reaps it; zero uses httpapi.DefaultArtifactRetention")
	artifactPreviewRetention := flag.Duration("artifact-preview-retention", 0,
		"how long a persisted \"temp\" (preview/intermediate) artifact is kept, deliberately much shorter than -artifact-retention; zero uses httpapi.DefaultArtifactPreviewRetention")
	studioCollab := flag.Bool("studio-collab", false,
		"serve collaboration rooms under /studio/v1/collab and run their turns on nodes that report agent_run; requires -studio and a control plane that has them")
	studioArtifactRetention := flag.Duration("studio-artifact-retention", 0,
		"how long the objects Studio writes to -artifact-storage itself (flow run inference images and uploaded run inputs) are kept before the file cleanup deletes them; zero uses httpapi.DefaultStudioArtifactRetention. Keep it well above -studio run deadlines")

	section("Local discovery / 本机发现")
	autoDiscover := flag.Bool("auto-discover", true,
		"discover configured local Ollama/vLLM services for the operator inventory; inference still uses connected Agents")
	autoDiscoverInterval := flag.Duration("auto-discover-interval", localdiscovery.DefaultInterval,
		"interval between scans for local AI services")
	localOllamaURL := flag.String("local-ollama-url", "http://127.0.0.1:11434",
		"Ollama inventory endpoint; set a container-reachable host address when needed, empty skips Ollama")
	localVLLMURL := flag.String("local-vllm-url", "http://127.0.0.1:8000",
		"vLLM inventory endpoint; set a container-reachable host address when needed, empty skips vLLM")

	section("Administration / 运维接口")
	adminAddr := flag.String("admin-addr", "",
		"address the operator inventory listener binds, e.g. 127.0.0.1:8091; empty disables it. Its token comes from AISW_GATEWAY_ADMIN_TOKEN")
	modelPullAddr := flag.String("model-pull-addr", "",
		"address the model-pull trigger/status listener binds, e.g. 127.0.0.1:8092 (STATUS.md's P2 model distribution subtask 2); empty disables it. Unlike -admin-addr this listener accepts writes, so it has its own token: AISW_GATEWAY_MODEL_PULL_TOKEN")
	remoteProvidersAddr := flag.String("remote-providers-addr", "",
		"address the remote providers push/status listener binds, e.g. 127.0.0.1:8094; empty disables it. The control plane relays Console-provisioned hosted providers through it as ciphertext sealed to each node's key. Its own token: AISW_GATEWAY_REMOTE_PROVIDERS_TOKEN")
	comfyUIManagedAddr := flag.String("comfyui-managed-addr", "",
		"address the ComfyUI Managed action/status listener binds, e.g. 127.0.0.1:8093 (STATUS.md's P2 ComfyUI Managed Docker deployment subtask 2); empty disables it. It is a separate write listener from -model-pull-addr with its own token: AISW_GATEWAY_COMFYUI_MANAGED_TOKEN")

	section("Agent installation / 节点安装")
	agentDistDir := flag.String("agent-dist-dir", "",
		"directory holding <version>/ subdirectories of Agent artifacts and bootstrap scripts, served at /agent/* for one-command installs; must be set together with -agent-public-url and needs -control-plane-addr")
	agentPublicURL := flag.String("agent-public-url", "",
		"this platform's public HTTPS origin, e.g. https://www.open7x.com, written into the served bootstrap scripts; must be set together with -agent-dist-dir")
	agentGitHubRepo := flag.String("agent-github-repo", "",
		"owner/name of the GitHub repository whose Releases hold the same Agent artifacts; advertised in the manifest only for vX.Y.Z versions")

	section("Logs and metrics / 日志与指标")
	metricsAddr := flag.String("metrics-addr", "127.0.0.1:9090",
		"address the Prometheus /metrics listener binds; loopback by default because the exposition names every connected node, empty disables it")
	logLevel := flag.String("log-level", "info", "log level: debug, info, warn, error")
	flag.Parse()

	if *showVersion {
		os.Stdout.WriteString("aiserveweave-gateway " + version + "\n")
		return nil
	}

	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(*logLevel)); err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	id := *replicaID
	if id == "" {
		host, err := os.Hostname()
		if err != nil {
			return errors.New("no -replica-id and the hostname is unavailable: " + err.Error())
		}
		id = host
	}

	// Asked to queue without the shared store a queue needs, the replica
	// refuses to start rather than silently answering 429 at once: the
	// operator opted in, and finding out at startup beats finding out from
	// traffic.
	// 要求排队却没有队列所需的共享存储时，副本拒绝启动，而不是悄悄地立即回答 429：运维已经
	// 明确开启，在启动时发现好过从流量里发现。
	if *tenantQueueMaxWait < 0 || *tenantQueueMaxWaiters < 0 {
		return errors.New("tenant queue wait and waiter count must be non-negative")
	}
	chatMaxWait := effectiveChatQueueMaxWait(flag.CommandLine, *redisAddr, *chatQueueMaxWait)
	if err := validateQueueFlags(*workflowQueueMaxWait, chatMaxWait, *redisAddr); err != nil {
		return err
	}
	// One Redis pool serves moderation, rate limiting, Messages continuations and both
	// queues' own scripts; asynq gets a separate pool (buildWorkflowQueue).
	// 一个 Redis 连接池服务于违规检查、限流、Messages 续接与两个队列自己的脚本；asynq 另用一个池
	// （buildWorkflowQueue）。
	var sharedRedis *redis.Client
	if *redisAddr != "" {
		// Short timeouts and one retry: every caller (rate limiting, the
		// queues, Messages continuations) fails open or answers at once when
		// Redis is down, so a Redis that stops answering must cost a request
		// about a second, not go-redis's default of three retries at 3s each.
		// 短超时、只重试一次：每个调用方（限流、队列、Messages 续接）在 Redis 故障时都会
		// fail-open 或立即作答，因此不再应答的 Redis 只应让请求付出约一秒，而不是 go-redis
		// 默认的三次重试、每次 3 秒。
		sharedRedis = redis.NewClient(&redis.Options{Addr: *redisAddr, DialTimeout: 2 * time.Second,
			ReadTimeout: time.Second, WriteTimeout: time.Second, MaxRetries: 1})
		defer sharedRedis.Close()
	}

	guard, err := moderation.Load(*moderationConfig, sharedRedis, nil)
	if err != nil {
		return err
	}

	// One registry for the whole process: the tunnel server, the scheduler
	// and the front door measure three points on the same request path, and
	// splitting them across registries would mean three endpoints whose
	// numbers cannot be subtracted from one another.
	//
	// 整个进程共用一个注册表：隧道服务端、调度器与前门测的是同一条请求路径上的三个
	// 点，把它们拆到不同注册表里，就意味着三个彼此的数字无法相减的端点。
	registry := metrics.New(
		tunnelserver.Descriptions(),
		scheduler.Descriptions(),
		httpapi.Descriptions(),
		waitqueue.Descriptions(),
		jobqueue.Descriptions(),
	)

	server, err := tunnelserver.New(tunnelserver.Config{
		ReplicaID: id,
		Logger:    logger,
		Metrics:   registry,
		// Measures each node's link RTT so the scheduler prefers the nearer
		// of equally loaded nodes; one tiny frame per node every 15s.
		// 测量每个节点的链路 RTT，使调度器在负载相同的节点中优先选近的；每节点每 15 秒一个小帧。
		PingInterval:        15 * time.Second,
		DisablePayloadDelta: !*requestDelta,
		SlotHint: &tunnelv1.SlotHint{
			MinSlots:  2,
			MaxSlots:  8,
			BulkSlots: 1,
		},
	})
	if err != nil {
		return err
	}

	localRuntimes, stopLocalInventory, err := startLocalInventory(ctx, logger, registry, *autoDiscover && *adminAddr != "", *autoDiscoverInterval, *localOllamaURL, *localVLLMURL)
	if err != nil {
		return err
	}
	defer stopLocalInventory()

	verifier, err := keyVerifier(*controlPlaneAddr, *controlPlaneToken, *keyCacheTTL, logger)
	if err != nil {
		return err
	}
	if *studioCollab && !*studio {
		return errors.New("-studio-collab requires -studio")
	}
	if *studio && verifier == nil {
		return errors.New("-studio requires -control-plane-addr: Studio sessions are verified by the control plane")
	}
	if verifier != nil {
		watchCtx, stopWatch := context.WithCancel(ctx)
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			verifier.RunRevocationWatch(watchCtx)
		}()
		defer func() {
			stopWatch()
			<-watchDone
		}()
	}

	// The Job persistence/recovery adapter shares -control-plane-addr and the
	// same token as key verification above — all three are this replica
	// talking to the same control plane about its own callers' business
	// (STATUS.md's J04/J05/J06). A deployment with no control plane
	// configured gets Gateway-local job tracking only, the same degrade
	// keyVerifier already returns nil for.
	//
	// Job 持久化/恢复适配器与上面的 key 校验共用 -control-plane-addr 与同一个
	// token——三者都是本副本就自己调用方的业务在与同一个控制面对话
	// （STATUS.md 的 J04/J05/J06）。未配置控制面的部署只得到仅限 Gateway 本地的
	// job 跟踪，与 keyVerifier 已经为此返回 nil 的退化相同。
	jobPersistence, err := jobPersistenceAdapter(*controlPlaneAddr, *controlPlaneToken, logger)
	if err != nil {
		return err
	}

	// The request-log client shares the same -control-plane-addr and token as
	// everything else above — this replica pushing its own front-door request
	// records to the control plane it already talks to (STATUS.md's P09/C28).
	// A deployment with no control plane configured gets no searchable
	// request history, the same degrade jobPersistenceAdapter already returns
	// nil for.
	//
	// 请求日志客户端与上面的一切共用同一个 -control-plane-addr 与 token——
	// 本副本把自己的前门请求记录推送给它本已在对话的那个控制面（STATUS.md 的
	// P09/C28）。未配置控制面的部署得不到可检索的请求历史，与
	// jobPersistenceAdapter 已经为此返回 nil 的退化相同。
	requestLogClient, err := requestLogClientAdapter(*controlPlaneAddr, *controlPlaneToken, logger)
	if err != nil {
		return err
	}

	// The usage-ledger client shares the same -control-plane-addr and token as
	// everything else above — this replica pushing its own per-tenant/model
	// token usage to the control plane it already talks to (STATUS.md's P2
	// usage ledger). A deployment with no control plane configured gets no
	// durable usage records, the same degrade requestLogClientAdapter already
	// returns nil for.
	//
	// 用量账本客户端与上面的一切共用同一个 -control-plane-addr 与 token——
	// 本副本把自己按租户/模型的 token 用量推送给它本已在对话的那个控制面
	// （STATUS.md 的 P2 用量账本）。未配置控制面的部署得不到持久化的用量
	// 记录，与 requestLogClientAdapter 已经为此返回 nil 的退化相同。
	usageLedgerClient, err := usageLedgerClientAdapter(*controlPlaneAddr, *controlPlaneToken, logger)
	if err != nil {
		return err
	}

	// The response-turn persistence client shares the same -control-plane-addr
	// and token as everything else above — this replica persisting and
	// continuing Responses API conversations against the control plane it
	// already talks to (STATUS.md's P2 "Responses 持久会话"). A deployment
	// with no control plane configured gets store and previous_response_id
	// refused exactly as they were before this feature existed, the same
	// degrade jobPersistenceAdapter already returns nil for.
	//
	// 轮次持久化客户端与上面的一切共用同一个 -control-plane-addr 与 token——
	// 本副本对着它本已在对话的那个控制面持久化并续接 Responses API 对话
	// （STATUS.md 的 P2「Responses 持久会话」）。未配置控制面的部署得到的
	// store 与 previous_response_id 行为，与本功能存在之前完全一样，均被
	// 拒绝——与 jobPersistenceAdapter 已经为此返回 nil 的退化相同。
	responsesPersist, err := responsesPersistAdapter(*controlPlaneAddr, *controlPlaneToken, logger)
	if err != nil {
		return err
	}

	// Templates are loaded (file mode) or pulled from a validated cache
	// (controlplane mode, P03) before anything starts serving: a manifest
	// that binds an input to a node it does not have is an operator mistake,
	// and failing here puts it on the operator's terminal instead of on a
	// caller's request an hour later.
	//
	// 模板在开始服务之前加载（文件模式）或从已校验缓存拉取（controlplane 模式，
	// P03）：把输入绑到不存在节点上的清单是运维的失误，在这里失败能把它摆在运维的
	// 终端上，而不是一小时后摆在某个调用方的请求上。
	workflowStatus, workflowHandle, workflowSyncer, err := configureWorkflows(ctx, *workflowSource, *workflowTemplates, *workflowStateFile, *controlPlaneAddr, *controlPlaneToken, *workflowSyncInterval)
	if err != nil {
		return err
	}
	logger.Info("workflow templates loaded", slog.Int("count", workflowHandle.Len()))

	if err := validateImagesWorkflow(workflowHandle, *imagesWorkflowID); err != nil {
		return err
	}

	// Which limiter this replica gets is a deployment question, not a code
	// one: one replica enforces exactly either way, and several replicas only
	// enforce the configured allowance when they share Redis. Without it each
	// admits a full allowance of its own, which is recorded rather than
	// silently accepted — see the README.
	//
	// 本副本用哪个限流器是部署问题而不是代码问题：单副本两种方式都精确，而多副本只有
	// 共享 Redis 时才真正执行配置的额度。没有它时每个副本各放行一份完整额度，这一点
	// 被记录下来而不是默默接受——见 README。
	limiter, err := rateLimiter(sharedRedis, logger)
	if err != nil {
		return err
	}
	limiter = ratelimit.WithConcurrencyWait(limiter, *tenantQueueMaxWait, *tenantQueueMaxWaiters)

	chatQueue, err := buildChatQueue(sharedRedis, id, *chatQueueName, chatMaxWait, *chatQueueRetryInterval, *chatQueueMaxWaiters, *chatQueueHeadWindow, registry, logger)
	if err != nil {
		return err
	}

	policy, err := scheduler.ParsePolicy(*schedulerPolicy)
	if err != nil {
		return err
	}
	var sharedCooldowns scheduler.SharedCooldowns
	if sharedRedis != nil && *sharedCooldownInterval > 0 {
		store, err := rediscooldown.New(sharedRedis, "")
		if err != nil {
			return err
		}
		sharedCooldowns = store
	}
	var sessionPins scheduler.SessionPins
	if sharedRedis != nil && *sessionAffinity {
		store, err := redissessionpin.New(sharedRedis, "")
		if err != nil {
			return err
		}
		sessionPins = store
	}
	sched := scheduler.New(server, scheduler.Config{
		Metrics:              registry,
		Logger:               logger,
		FailureThreshold:     *breakerFailureThreshold,
		BaseCooldown:         *breakerBaseCooldown,
		MaxCooldown:          *breakerMaxCooldown,
		RateLimitCooldown:    *rateLimitCooldown,
		MaxRateLimitCooldown: *maxRateLimitCooldown,
		SessionAffinity:      *sessionAffinity,
		Policy:               policy,
		PrefixBytes:          *schedulerPrefixBytes,
		ChatQueue:            chatQueue,
		UnavailableWait:      *modelUnavailableWait,
		QuotaLowPercent:      *quotaLowPercent,
		QuotaExpiringPercent: *quotaExpiringPercent,
		SharedCooldowns:      sharedCooldowns,
		SessionPins:          sessionPins,
		SessionPinTTL:        *sessionPinTTL,
	})
	if sharedCooldowns != nil {
		cooldownCtx, stopCooldowns := context.WithCancel(ctx)
		cooldownDone := make(chan struct{})
		go func() { defer close(cooldownDone); sched.RunSharedCooldowns(cooldownCtx, *sharedCooldownInterval) }()
		defer func() { stopCooldowns(); <-cooldownDone }()
		logger.Info("rate-limit cooldowns are shared fleet-wide", slog.Duration("interval", *sharedCooldownInterval))
	}
	routeStatus, routeSyncer, err := configureRoutes(ctx, *routeSource, *modelRoutes, *routeStateFile, *controlPlaneAddr, *controlPlaneToken, *routeSyncInterval, sched.SetRoutes)
	if err != nil {
		return err
	}
	if routeSyncer != nil {
		syncCtx, stopSync := context.WithCancel(ctx)
		syncDone := make(chan struct{})
		go func() { defer close(syncDone); routeSyncer.Run(syncCtx) }()
		defer func() { stopSync(); <-syncDone }()
	}
	if workflowSyncer != nil {
		syncCtx, stopSync := context.WithCancel(ctx)
		syncDone := make(chan struct{})
		go func() { defer close(syncDone); workflowSyncer.Run(syncCtx) }()
		defer func() { stopSync(); <-syncDone }()
	}

	artifactStorage, err := buildArtifactStorage(*artifactStorageKind, *artifactStorageLocalDir,
		*artifactStorageS3Endpoint, *artifactStorageS3Region, *artifactStorageS3Bucket, *artifactStorageS3Prefix, *artifactStorageS3PathStyle,
		*artifactStorageS3AccessKeyIDFile, *artifactStorageS3SecretAccessKeyFile,
		*artifactStorageWebDAVURL, *artifactStorageWebDAVDir, *artifactStorageWebDAVUsernameFile, *artifactStorageWebDAVPasswordFile)
	if err != nil {
		return err
	}

	httpCfg := httpapi.Config{
		Moderation:               guard,
		APIKeys:                  splitCommaList(*apiKeys),
		Logger:                   logger,
		Metrics:                  registry,
		Workflows:                workflowHandle,
		Limiter:                  limiter,
		ArtifactStorage:          artifactStorage,
		ArtifactCopyTimeout:      *artifactCopyTimeout,
		ArtifactCleanupInterval:  *artifactCleanupInterval,
		ArtifactRetention:        *artifactRetention,
		ArtifactPreviewRetention: *artifactPreviewRetention,
		AllowedUploadExtensions:  splitCommaList(*allowedUploadExtensions),
		ImagesWorkflowID:         *imagesWorkflowID,
		ImagesGenerationTimeout:  *imagesGenerationTimeout,
	}
	// An absent control-plane verifier must not shadow static API keys.
	// 未配置控制面时，不能让持有空指针的接口覆盖静态密钥鉴权。
	if verifier != nil {
		httpCfg.Verifier = verifier
	}
	// jobPersistence is assigned to both interface-typed fields only when it
	// is genuinely non-nil: httpapi.Config's fields are interfaces, and
	// assigning a nil *GatewayPersister to them directly would box a
	// non-nil interface holding a nil pointer — see jobPersistenceAdapter's
	// own doc comment for why that trap matters here.
	//
	// jobPersistence 只在它确实非 nil 时才被赋给这两个接口类型字段：
	// httpapi.Config 的这些字段是接口，直接赋值一个 nil *GatewayPersister
	// 会装箱出一个「非 nil 接口持有 nil 指针」——这个陷阱为何要紧，见
	// jobPersistenceAdapter 自己的文档注释。
	if jobPersistence != nil {
		httpCfg.JobPersistClient = jobPersistence
		httpCfg.JobRecoveryClient = jobPersistence
		httpCfg.ArtifactCleanupClient = jobPersistence
		httpCfg.ArtifactRecoveryClient = jobPersistence
	}
	// Tenants' own object storage is read from the same control plane; a
	// control plane that predates it answers that no tenant has any.
	// 租户自有对象存储从同一个控制面读取；尚不支持它的控制面会答复所有租户都没有配置。
	if *controlPlaneAddr != "" {
		token := *controlPlaneToken
		if token == "" {
			token = os.Getenv(controlPlaneTokenEnv)
		}
		tenantStorage, err := controlplaneclient.NewTenantStorageClient(controlplaneclient.JobsClientConfig{Endpoint: *controlPlaneAddr, Token: token})
		if err != nil {
			return err
		}
		httpCfg.TenantStorage = tenantStorage
		// Every file written is recorded in the control plane's files
		// table, and the file cleanup deletes expired ones by those records.
		// 写入的每个文件都记录到控制面的 files 表，文件清理按这些记录删除过期文件。
		files, err := controlplaneclient.NewFilesClient(controlplaneclient.JobsClientConfig{Endpoint: *controlPlaneAddr, Token: token})
		if err != nil {
			return err
		}
		httpCfg.FileRegistry = files
		// The Volcengine Ark key a tenant's Studio video node uses comes
		// from the same control plane.
		// 租户 Studio 视频节点所用的火山方舟 Key 也从同一个控制面读取。
		ark, err := controlplaneclient.NewArkClient(controlplaneclient.JobsClientConfig{Endpoint: *controlPlaneAddr, Token: token})
		if err != nil {
			return err
		}
		httpCfg.Ark = ark
	}
	// Same guard, same reason: requestLogClient is a concrete
	// *controlplaneclient.RequestLogsClient, and httpCfg.RequestLogClient is
	// an interface field, so a bare assignment of a nil pointer would box a
	// non-nil interface holding nil — see requestLogClientAdapter's doc
	// comment.
	//
	// 同样的防护，同样的理由：requestLogClient 是一个具体的
	// *controlplaneclient.RequestLogsClient，而 httpCfg.RequestLogClient 是
	// 接口字段，裸赋值一个 nil 指针会装箱出一个「非 nil 接口持有 nil」——见
	// requestLogClientAdapter 的文档注释。
	if requestLogClient != nil {
		httpCfg.RequestLogClient = requestLogClient
	}
	// Same guard, same reason: usageLedgerClient is a concrete
	// *controlplaneclient.UsageLedgerClient, and httpCfg.UsageLedgerClient is
	// an interface field, so a bare assignment of a nil pointer would box a
	// non-nil interface holding nil — see usageLedgerClientAdapter's doc
	// comment.
	//
	// 同样的防护，同样的理由：usageLedgerClient 是一个具体的
	// *controlplaneclient.UsageLedgerClient，而 httpCfg.UsageLedgerClient 是
	// 接口字段，裸赋值一个 nil 指针会装箱出一个「非 nil 接口持有 nil」——见
	// usageLedgerClientAdapter 的文档注释。
	if usageLedgerClient != nil {
		httpCfg.UsageLedgerClient = usageLedgerClient
		if sharedRedis != nil {
			options := *sharedRedis.Options()
			options.ContextTimeoutEnabled = true
			usageRedis := redis.NewClient(&options)
			defer usageRedis.Close()
			httpCfg.UsageLedgerRedis = usageRedis
			httpCfg.UsageLedgerConsumer = id
		}
	}
	// Same guard, same reason: responsesPersist is a concrete
	// *controlplaneclient.ResponsesPersister, and httpCfg.ResponsesClient is
	// an interface field, so a bare assignment of a nil pointer would box a
	// non-nil interface holding nil — see responsesPersistAdapter's doc
	// comment.
	//
	// 同样的防护，同样的理由：responsesPersist 是一个具体的
	// *controlplaneclient.ResponsesPersister，而 httpCfg.ResponsesClient 是
	// 接口字段，裸赋值一个 nil 指针会装箱出一个「非 nil 接口持有 nil」——见
	// responsesPersistAdapter 的文档注释。
	if responsesPersist != nil {
		httpCfg.ResponsesClient = responsesPersist
	}
	if sharedRedis != nil {
		httpCfg.MessagesSessions = messagesession.NewRedis(sharedRedis)
	}
	workflowQueue, closeWorkflowQueue, err := buildWorkflowQueue(*redisAddr, sharedRedis, id, *workflowQueueName,
		*workflowQueueMaxWait, *workflowQueueRetryInterval, *workflowQueueMaxWaiters, *workflowQueueConcurrency, registry, logger)
	if err != nil {
		return err
	}
	defer closeWorkflowQueue()
	httpCfg.WorkflowQueue = workflowQueue
	if *studio {
		// Assigned only when enabled: a nil *Verifier boxed into the interface
		// would not be a nil interface, and would mount the Studio API.
		// 仅在开启时赋值：装箱进接口的 nil *Verifier 不是 nil 接口，会误挂载 Studio API。
		httpCfg.StudioSessions = verifier
		token := *controlPlaneToken
		if token == "" {
			token = os.Getenv(controlPlaneTokenEnv)
		}
		conversations, err := controlplaneclient.NewStudioClient(controlplaneclient.StudioClientConfig{Endpoint: *controlPlaneAddr, Token: token})
		if err != nil {
			return err
		}
		httpCfg.StudioStore = conversations
		httpCfg.StudioFlows = conversations
		if *studioCollab {
			httpCfg.StudioCollab = conversations
			logger.Info("serving collaboration rooms and claiming their turns")
		}
		httpCfg.StudioReplicaID = id
		httpCfg.StudioArtifactRetention = *studioArtifactRetention
		logger.Info("serving the Studio API at /studio/v1")
	}
	front := httpapi.New(sched, httpCfg)

	// The docs routes are registered on a mux that wraps front rather than
	// inside httpapi: they describe the API and answer to nobody, so they
	// must not sit behind the API key check front's own routes require.
	//
	// 文档路由注册在包着 front 的 mux 上，而不是 httpapi 内部：它们描述的是这个 API、
	// 不对任何人认证，因此不能落在 front 自己那些路由所要求的 API Key 校验之后。
	topMux := http.NewServeMux()
	if err := mountDocs(topMux); err != nil {
		return err
	}
	// The /agent/* entry is public for the same reason as the docs: it hands
	// out the Agent and its install scripts to machines that hold no API key
	// yet. It exists only when both -agent-dist-dir and -agent-public-url are
	// given; one without the other refuses to start.
	//
	// /agent/* 入口与文档一样是公开的：它把 Agent 及其安装脚本交给尚未持有任何 API Key 的
	// 机器。只有同时给出 -agent-dist-dir 与 -agent-public-url 才存在；只给其一则拒绝启动。
	if *agentDistDir != "" || *agentPublicURL != "" {
		token := *controlPlaneToken
		if token == "" {
			token = os.Getenv(controlPlaneTokenEnv)
		}
		agent, err := agentdist.New(agentdist.Config{
			DistDir:         *agentDistDir,
			Version:         version,
			PublicURL:       *agentPublicURL,
			GitHubRepo:      *agentGitHubRepo,
			ControlPlaneURL: *controlPlaneAddr,
			Token:           token,
			Logger:          logger,
		})
		if err != nil {
			return err
		}
		agent.Mount(topMux)
		logger.Info("serving Agent installs", slog.String("agent_dist_dir", *agentDistDir), slog.String("agent_public_url", *agentPublicURL))
	}
	topMux.Handle("/", front)
	httpServer := newHTTPServer(*addr, topMux)
	httpServeErr := make(chan error, 1)
	go func() { httpServeErr <- httpServer.ListenAndServe() }()
	logger.Info("gateway started", slog.String("addr", *addr), slog.String("replica_id", id))

	// The operator inventory listener is off unless an address is given, and
	// it refuses to start without a token: a fleet inventory is not something
	// to serve unauthenticated because a variable was unset. Its failure is
	// returned rather than logged, unlike the metrics listener's — an
	// operator who asked for this listener and did not get it should find out
	// at startup, not when a console shows an empty fleet.
	//
	// 运维清单监听器在未给出地址时不启用，且没有 token 时拒绝启动：机群清单不该因为
	// 某个变量没设置就以未认证的方式提供出去。它的失败是返回而不是记录日志，这与指标
	// 监听器不同——一个要求启用它却没能启用的运维，应当在启动时就发现，而不是在控制台
	// 显示出一个空机群时才发现。
	var adminServer *http.Server
	if *adminAddr == "" {
		logger.Info("no -admin-addr; this replica serves no operator inventory")
	} else {
		adminHandler, err := adminapi.New(adminapi.Config{
			Token:                os.Getenv("AISW_GATEWAY_ADMIN_TOKEN"),
			Routes:               routeStatus,
			Workflows:            workflowStatus,
			Nodes:                server.Nodes,
			LocalRuntimes:        localRuntimes,
			Jobs:                 front.JobsFor,
			Templates:            front.Templates,
			ComfyUIManagedStatus: server.ComfyUIManagedStatus,
			ReplicaID:            id,
		})
		if err != nil {
			return err
		}
		// The port is bound here, before anything is announced, so a bind
		// failure is returned from run() rather than logged next to a line
		// claiming the listener is up. ListenAndServe in a goroutine cannot
		// do that: it binds after the caller has moved on, and an address
		// already in use becomes a log line under a "listening" one.
		//
		// 端口在这里绑定，早于任何宣告，因此绑定失败是从 run() 返回，而不是被记在一行
		// 声称监听器已就绪的日志旁边。在协程里调用 ListenAndServe 做不到这一点：它在
		// 调用方已经继续往下走之后才绑定，于是「地址已被占用」变成了一条压在
		// 「listening」下面的日志。
		adminListener, err := net.Listen("tcp", *adminAddr)
		if err != nil {
			return err
		}
		adminServer = newHTTPServer("", adminHandler)
		go func() {
			if err := adminServer.Serve(adminListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("operator inventory listener stopped", slog.Any("error", err))
			}
		}()
		logger.Info("operator inventory listening", slog.String("admin_addr", adminListener.Addr().String()))
	}

	// The model-pull listener is a second, separate operator port (STATUS.md's
	// P2 model distribution subtask 2): unlike -admin-addr it accepts writes
	// — a trigger makes a connected node start downloading — so it gets its
	// own token and its own bind failure, same reasoning as -admin-addr's,
	// with a strictly higher bar because the abuse it gates is a write.
	//
	// 模型拉取监听器是第二个、独立的运维端口（STATUS.md P2 模型分发子任务
	// 二）：与 -admin-addr 不同，它接受写操作——一次触发会让已连接节点开始下
	// 载——因此它有自己的 token、自己的绑定失败处理，理由与 -admin-addr 相
	// 同，但门槛更高，因为它挡住的是一次写操作的滥用。
	var modelPullServer *http.Server
	if *modelPullAddr == "" {
		logger.Info("no -model-pull-addr; this replica accepts no model-pull triggers")
	} else {
		modelPullHandler, err := modelpullapi.New(modelpullapi.Config{
			Token:   os.Getenv("AISW_GATEWAY_MODEL_PULL_TOKEN"),
			Trigger: server.TriggerModelPull,
			Status:  server.ModelPullStatus,
		})
		if err != nil {
			return err
		}
		modelPullListener, err := net.Listen("tcp", *modelPullAddr)
		if err != nil {
			return err
		}
		modelPullServer = newHTTPServer("", modelPullHandler)
		go func() {
			if err := modelPullServer.Serve(modelPullListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("model-pull listener stopped", slog.Any("error", err))
			}
		}()
		logger.Info("model-pull listening", slog.String("model_pull_addr", modelPullListener.Addr().String()))
	}

	// The remote providers listener relays Console-provisioned hosted
	// providers, sealed by the control plane to each node's certificate key,
	// to connected nodes. It is a write listener with its own token, like
	// -model-pull-addr, and it never sees an API key in the clear.
	//
	// 远程供应商监听器把控制面封装给各节点证书密钥的、经 Console 配置的托管供应商转发给
	// 已连接节点。它与 -model-pull-addr 一样是带独立 token 的写监听器，从不接触明文 API Key。
	var remoteProvidersServer *http.Server
	if *remoteProvidersAddr == "" {
		logger.Info("no -remote-providers-addr; this replica relays no remote providers")
	} else {
		remoteProvidersHandler, err := remoteprovidersapi.New(remoteprovidersapi.Config{
			Token:  os.Getenv("AISW_GATEWAY_REMOTE_PROVIDERS_TOKEN"),
			Send:   server.SendRemoteProviders,
			Status: server.RemoteProvidersStatus,
		})
		if err != nil {
			return err
		}
		remoteProvidersListener, err := net.Listen("tcp", *remoteProvidersAddr)
		if err != nil {
			return err
		}
		remoteProvidersServer = newHTTPServer("", remoteProvidersHandler)
		go func() {
			if err := remoteProvidersServer.Serve(remoteProvidersListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("remote providers listener stopped", slog.Any("error", err))
			}
		}()
		logger.Info("remote providers listening", slog.String("remote_providers_addr", remoteProvidersListener.Addr().String()))
	}

	// The ComfyUI Managed listener is a third, separate operator port
	// (STATUS.md's P2 ComfyUI Managed Docker deployment subtask 2): it also
	// accepts writes — an action can stop or restart a connected node's
	// container — but controls a different capability from -model-pull-addr,
	// so it gets its own token rather than sharing one; a leaked token's
	// blast radius should match the one capability it unlocks, not both.
	// HasActiveJob wires in front's own job routing table (built above at
	// line 430) so a RESTART can be refused while this replica still has a
	// non-terminal job bound to the target node (STATUS.md's P2 "排空升级检
	// 查") — the drain check comfyuimanagedapi's own doc comment describes.
	//
	// ComfyUI Managed 监听器是第三个、独立的运维端口（STATUS.md P2 ComfyUI
	// Managed Docker 部署子任务二）：它同样接受写操作——一个动作能停止或重启
	// 已连接节点的容器——但控制的是与 -model-pull-addr 不同的能力，因此它有
	// 自己的 token 而不是共用一个；一个泄漏的 token，其爆炸半径应该只对应
	// 它解锁的那一种能力，而不是两种都算上。HasActiveJob 接上了 front 自己
	// 的 job 路由表（上面第 430 行构造），这样本副本仍有非终态 job 绑定在
	// 目标节点上时，RESTART 就能被拒绝（STATUS.md 的 P2「排空升级检
	// 查」）——细节见 comfyuimanagedapi 自己的文档注释。
	var comfyUIManagedServer *http.Server
	if *comfyUIManagedAddr == "" {
		logger.Info("no -comfyui-managed-addr; this replica accepts no comfyui managed actions")
	} else {
		comfyUIManagedHandler, err := comfyuimanagedapi.New(comfyuimanagedapi.Config{
			Token:                    os.Getenv("AISW_GATEWAY_COMFYUI_MANAGED_TOKEN"),
			Trigger:                  server.TriggerComfyUIManagedAction,
			Status:                   server.ComfyUIManagedStatus,
			HasActiveJob:             front.HasActiveJobOnNode,
			TriggerCustomNodeInstall: server.TriggerComfyUIManagedCustomNodeInstall,
		})
		if err != nil {
			return err
		}
		comfyUIManagedListener, err := net.Listen("tcp", *comfyUIManagedAddr)
		if err != nil {
			return err
		}
		comfyUIManagedServer = newHTTPServer("", comfyUIManagedHandler)
		go func() {
			if err := comfyUIManagedServer.Serve(comfyUIManagedListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("comfyui managed listener stopped", slog.Any("error", err))
			}
		}()
		logger.Info("comfyui managed listening", slog.String("comfyui_managed_addr", comfyUIManagedListener.Addr().String()))
	}

	// The metrics listener's failure is logged rather than returned: losing
	// observability is bad, and taking a serving Gateway down over it would
	// be worse.
	//
	// 指标监听器的失败只记录、不返回：失去可观测性很糟，但为此让一个正在服务的
	// Gateway 停机更糟。
	var metricsServer *http.Server
	if *metricsAddr == "" {
		logger.Warn("no -metrics-addr; this replica exports no metrics")
	} else {
		metricsServer = registry.Server(*metricsAddr)
		go func() {
			if err := metricsServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("metrics listener stopped", slog.Any("error", err))
			}
		}()
		logger.Info("metrics listening", slog.String("metrics_addr", *metricsAddr))
	}

	var (
		grpcServer *grpc.Server
		tunnelLis  net.Listener
		tunnelErr  = make(chan error, 1)
	)
	if *tunnelAddr == "" {
		logger.Warn("no -tunnel-addr; no Agent can connect to this replica")
	} else {
		creds, err := tunnelCredentials(*certFile, *keyFile, *clientCAFile)
		if err != nil {
			return err
		}
		tunnelLis, err = net.Listen("tcp", *tunnelAddr)
		if err != nil {
			return err
		}
		grpcServer = grpc.NewServer(
			grpc.Creds(tunnelserver.RecordDisconnects(creds)),
			// A home network's NAT ages an idle mapping out in minutes. The
			// transport-level ping keeps the mapping alive from this side
			// too, so a silent tunnel does not quietly stop existing. The
			// values are shared with the Agent (tunnelwire.KeepaliveTimeout).
			grpc.KeepaliveParams(keepalive.ServerParameters{
				Time:    tunnelwire.KeepaliveInterval,
				Timeout: tunnelwire.KeepaliveTimeout,
			}),
			grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
				MinTime:             10 * time.Second,
				PermitWithoutStream: true,
			}),
			// Match the Agent's limit so a full-size native Messages event or
			// frame is never refused by gRPC's 4 MiB default.
			// 与 Agent 的上限一致，满尺寸的原生 Messages 事件或帧不会被 gRPC 默认的 4 MiB 拒绝。
			grpc.MaxRecvMsgSize(tunnelwire.MaxTunnelMessageBytes),
		)
		tunnelv1.RegisterTunnelServer(grpcServer, server)
		go func() { tunnelErr <- grpcServer.Serve(tunnelLis) }()
		logger.Info("tunnel listening",
			slog.String("replica_id", id),
			slog.String("tunnel_addr", tunnelLis.Addr().String()))
	}

	registryErr := make(chan error, 1)
	if *registryAddr != "" {
		endpoint := *advertiseAddr
		if endpoint == "" {
			endpoint = *tunnelAddr
		}
		registryJoinToken, err := loadSecretFile(*registryJoinTokenFile)
		if err != nil {
			return err
		}
		go func() {
			registryErr <- registryclient.Run(ctx, registryclient.Config{
				Addr:         *registryAddr,
				CAFile:       *registryCA,
				ReplicaID:    id,
				Endpoint:     endpoint,
				GatewayToken: registryJoinToken,
				Logger:       logger,
			}, server)
		}()
		logger.Info("joining registry roster", slog.String("registry_addr", *registryAddr))
	} else {
		logger.Warn("no -registry-addr; the replica roster must be set manually via Server.SetRoster")
	}

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining connected nodes")
	case err := <-httpServeErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case err := <-tunnelErr:
		if err != nil {
			return err
		}
	case err := <-registryErr:
		if err != nil {
			return err
		}
	}

	// The HTTP API is shut down first, and given the tunnel's own drain
	// grace to finish in-flight requests: those requests are still running
	// on the tunnel, so closing the tunnel first would cut them short
	// instead of letting them complete.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), drainGrace)
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Warn("HTTP API did not shut down within the grace period", slog.Any("error", err))
	}
	cancel()

	// The background job syncer is stopped before the tunnel: it dispatches
	// through the same scheduler, and stopping it here avoids a burst of
	// "node is not connected" warnings against a tunnel that is closing on
	// purpose rather than one that failed.
	//
	// 后台 job 同步器在隧道之前停止：它经由同一个调度器分派，在这里停止它能避免
	// 对着一条正在有意关闭而非故障的隧道打出一串「node is not connected」告警。
	front.Close()

	if grpcServer != nil {
		// Ask the Agents to leave first, then stop accepting: GracefulStop
		// alone would wait for streams that are long-lived by design and
		// never end on their own.
		server.Close("gateway replica shutting down", drainGrace)
		stopped := make(chan struct{})
		go func() {
			grpcServer.GracefulStop()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(drainGrace):
			logger.Warn("nodes did not disconnect within the grace period; closing the listener")
			grpcServer.Stop()
			<-stopped
		}
	}

	// The metrics endpoint is closed last, so a scrape landing during the
	// drain still sees the node count going to zero rather than a refused
	// connection.
	//
	// 指标端点最后关闭，这样落在排空期间的一次抓取仍能看到节点数归零，而不是一个被
	// 拒绝的连接。
	if metricsServer != nil {
		_ = metricsServer.Close()
	}
	if adminServer != nil {
		_ = adminServer.Close()
	}
	if modelPullServer != nil {
		_ = modelPullServer.Close()
	}
	if remoteProvidersServer != nil {
		_ = remoteProvidersServer.Close()
	}
	if comfyUIManagedServer != nil {
		_ = comfyUIManagedServer.Close()
	}

	logger.Info("gateway stopped")
	return nil
}

// controlPlaneTokenEnv is where the control plane token is read from when the
// flag is empty. An environment variable is not secret either, but it does not
// appear in `ps` output the way a flag does, which is the difference between a
// secret readable by the operator and one readable by every user on the host.
//
// controlPlaneTokenEnv 是 flag 为空时读取控制面 token 的来源。环境变量同样算不上
// 保密，但它不像 flag 那样出现在 `ps` 输出里——这正是「运维可读的秘密」与「主机上
// 每个用户都可读的秘密」之间的区别。
const controlPlaneTokenEnv = "AISW_CONTROL_PLANE_TOKEN"

// keyVerifier builds the control plane verifier, or returns nil when no
// control plane is configured, in which case the static -api-keys list is used.
//
// keyVerifier 构建控制面校验器；未配置控制面时返回 nil，此时使用静态的 -api-keys
// 列表。
func keyVerifier(addr, token string, cacheTTL time.Duration, logger *slog.Logger) (*controlplaneclient.Verifier, error) {
	if addr == "" {
		return nil, nil
	}
	if token == "" {
		token = os.Getenv(controlPlaneTokenEnv)
	}
	verifier, err := controlplaneclient.New(controlplaneclient.Config{
		Endpoint: addr,
		Token:    token,
		CacheTTL: cacheTTL,
		Logger:   logger,
	})
	if err != nil {
		return nil, err
	}
	logger.Info("verifying API keys against the control plane",
		slog.String("control_plane_addr", addr),
		slog.Duration("key_cache_ttl", cacheTTL))
	return verifier, nil
}

// jobPersistenceAdapter builds the Gateway's side of the control plane's Job
// persistence and recovery API, or returns nil when no control plane is
// configured — mirroring keyVerifier's own degrade path.
//
// It returns the concrete *controlplaneclient.GatewayPersister rather than
// either interface it satisfies (httpapi.JobPersistClient,
// httpapi.JobRecoveryClient), so the call site can nil-check it once before
// assigning it to both httpapi.Config fields. Returning an interface type
// instead would risk the classic trap: a nil *GatewayPersister boxed into an
// interface is not itself a nil interface, so httpapi.New's own
// `cfg.JobPersistClient != nil` check would wrongly read true for a Gateway
// that configured no control plane at all.
//
// jobPersistenceAdapter 构建 Gateway 一侧的控制面 Job 持久化与恢复 API 客户端；
// 未配置控制面时返回 nil——与 keyVerifier 自己的退化路径一致。
//
// 它返回具体的 *controlplaneclient.GatewayPersister，而不是它所满足的任一
// 接口（httpapi.JobPersistClient、httpapi.JobRecoveryClient），好让调用点
// 一次性做完 nil 检查，再把它赋给两个 httpapi.Config 字段。若改为返回接口
// 类型，会冒经典陷阱的风险：一个装箱进接口的 nil *GatewayPersister，本身
// 不是一个 nil 接口，httpapi.New 自己的 `cfg.JobPersistClient != nil` 检查
// 就会在一个根本没配置控制面的 Gateway 上错误地读出 true。
func jobPersistenceAdapter(addr, token string, logger *slog.Logger) (*controlplaneclient.GatewayPersister, error) {
	if addr == "" {
		return nil, nil
	}
	if token == "" {
		token = os.Getenv(controlPlaneTokenEnv)
	}
	client, err := controlplaneclient.NewJobsClient(controlplaneclient.JobsClientConfig{
		Endpoint: addr,
		Token:    token,
	})
	if err != nil {
		return nil, err
	}
	logger.Info("persisting and recovering job records against the control plane", slog.String("control_plane_addr", addr))
	return controlplaneclient.NewGatewayPersister(client), nil
}

// requestLogClientAdapter builds the Gateway's side of the control plane's
// request-log push API, or returns nil when no control plane is configured
// — mirroring jobPersistenceAdapter's own degrade path and its "return the
// concrete type" reasoning: see that function's doc comment for why a nil
// *controlplaneclient.RequestLogsClient must never be assigned directly
// into an httpapi.Config interface field.
//
// requestLogClientAdapter 构建 Gateway 一侧的控制面请求日志推送 API 客户端，
// 或在未配置控制面时返回 nil——与 jobPersistenceAdapter 自己的退化路径及其
// "返回具体类型"的理由相同：为什么一个 nil 的
// *controlplaneclient.RequestLogsClient 绝不能被直接赋给 httpapi.Config 的
// 接口字段，见该函数的文档注释。
func requestLogClientAdapter(addr, token string, logger *slog.Logger) (*controlplaneclient.RequestLogsClient, error) {
	if addr == "" {
		return nil, nil
	}
	if token == "" {
		token = os.Getenv(controlPlaneTokenEnv)
	}
	client, err := controlplaneclient.NewRequestLogsClient(controlplaneclient.RequestLogsClientConfig{
		Endpoint: addr,
		Token:    token,
	})
	if err != nil {
		return nil, err
	}
	logger.Info("pushing request logs to the control plane", slog.String("control_plane_addr", addr))
	return client, nil
}

// usageLedgerClientAdapter builds the Gateway's side of the control plane's
// usage-ledger push API (STATUS.md's P2 usage ledger), or returns nil when
// no control plane is configured — mirroring requestLogClientAdapter's own
// degrade path and its "return the concrete type" reasoning: see that
// function's doc comment for why a nil
// *controlplaneclient.UsageLedgerClient must never be assigned directly
// into an httpapi.Config interface field.
//
// usageLedgerClientAdapter 构建 Gateway 一侧的控制面用量账本推送 API 客户端
// （STATUS.md 的 P2 用量账本），或在未配置控制面时返回 nil——与
// requestLogClientAdapter 自己的退化路径及其"返回具体类型"的理由相同：为
// 什么一个 nil 的 *controlplaneclient.UsageLedgerClient 绝不能被直接赋给
// httpapi.Config 的接口字段，见该函数的文档注释。
func usageLedgerClientAdapter(addr, token string, logger *slog.Logger) (*controlplaneclient.UsageLedgerClient, error) {
	if addr == "" {
		return nil, nil
	}
	if token == "" {
		token = os.Getenv(controlPlaneTokenEnv)
	}
	client, err := controlplaneclient.NewUsageLedgerClient(controlplaneclient.UsageLedgerClientConfig{
		Endpoint: addr,
		Token:    token,
	})
	if err != nil {
		return nil, err
	}
	logger.Info("pushing usage records to the control plane", slog.String("control_plane_addr", addr))
	return client, nil
}

// responsesPersistAdapter builds the Gateway's side of the control plane's
// Response-turn persistence API (STATUS.md's P2 "Responses 持久会话"), or
// returns nil when no control plane is configured — mirroring
// jobPersistenceAdapter's own degrade path and its "return the concrete
// type" reasoning: see that function's doc comment for why a nil
// *controlplaneclient.ResponsesPersister must never be assigned directly
// into an httpapi.Config interface field.
//
// responsesPersistAdapter 构建 Gateway 一侧的控制面 Response 轮次持久化 API
// 客户端（STATUS.md 的 P2「Responses 持久会话」），或在未配置控制面时返回
// nil——与 jobPersistenceAdapter 自己的退化路径及其"返回具体类型"的理由
// 相同：为什么一个 nil 的 *controlplaneclient.ResponsesPersister 绝不能被
// 直接赋给 httpapi.Config 的接口字段，见该函数的文档注释。
func responsesPersistAdapter(addr, token string, logger *slog.Logger) (*controlplaneclient.ResponsesPersister, error) {
	if addr == "" {
		return nil, nil
	}
	if token == "" {
		token = os.Getenv(controlPlaneTokenEnv)
	}
	client, err := controlplaneclient.NewResponsesClient(controlplaneclient.ResponsesClientConfig{
		Endpoint: addr,
		Token:    token,
	})
	if err != nil {
		return nil, err
	}
	logger.Info("persisting Responses API conversation history against the control plane", slog.String("control_plane_addr", addr))
	return controlplaneclient.NewResponsesPersister(client), nil
}

// splitCommaList parses a comma-separated flag value, trimming whitespace
// and dropping empty entries.
// rateLimiter builds the quota limiter this replica enforces with.
//
// rateLimiter 构造本副本用于执行配额的限流器。
func rateLimiter(client *redis.Client, logger *slog.Logger) (ratelimit.Limiter, error) {
	if client == nil {
		logger.Warn("no -redis-addr: rate limits are enforced per replica, so a fleet of N replicas admits N times each tenant's configured allowance")
		return ratelimit.NewMemory(ratelimit.MemoryConfig{}), nil
	}
	limiter, err := ratelimit.NewRedis(ratelimit.RedisConfig{Client: client})
	if err != nil {
		return nil, err
	}
	logger.Info("rate limits are enforced fleet-wide", slog.String("redis_addr", client.Options().Addr))
	return limiter, nil
}

// jobqueueDefaultMaxLength is -workflow-queue-max-waiters' default.
const jobqueueDefaultMaxLength = 64

const (
	chatQueueMaxWaitFlag    = "chat-queue-max-wait"
	defaultChatQueueMaxWait = 180 * time.Second
)

// The implicit default needs Redis. Keep an explicit value so validation can
// reject a positive wait when the operator has not configured Redis.
func effectiveChatQueueMaxWait(flags *flag.FlagSet, redisAddr string, maxWait time.Duration) time.Duration {
	if redisAddr != "" {
		return maxWait
	}
	var explicitWait time.Duration
	flags.Visit(func(f *flag.Flag) {
		if f.Name == chatQueueMaxWaitFlag {
			explicitWait = maxWait
		}
	})
	return explicitWait
}

// validateQueueFlags refuses a queue that is turned on without -redis-addr:
// both queues are cluster-wide and live in Redis.
//
// validateQueueFlags 拒绝在没有 -redis-addr 的情况下开启队列：两个队列都是全集群的，
// 都存放在 Redis 中。
func validateQueueFlags(workflowMaxWait, chatMaxWait time.Duration, redisAddr string) error {
	if redisAddr != "" {
		return nil
	}
	if workflowMaxWait > 0 {
		return errors.New("-workflow-queue-max-wait requires -redis-addr: the workflow queue is shared by every replica through Redis")
	}
	if chatMaxWait > 0 {
		return errors.New("-chat-queue-max-wait requires -redis-addr: the chat wait queue is shared by every replica through Redis")
	}
	return nil
}

// buildChatQueue returns the cluster-wide chat wait queue, or nil when
// -chat-queue-max-wait is zero.
//
// buildChatQueue 返回全集群对话等待队列；-chat-queue-max-wait 为零时返回 nil。
func buildChatQueue(client *redis.Client, replicaID, name string, maxWait, retryInterval time.Duration, maxWaiters, headWindow int, registry *metrics.Registry, logger *slog.Logger) (scheduler.WaitQueue, error) {
	if maxWait <= 0 {
		return nil, nil
	}
	q, err := waitqueue.New(waitqueue.Config{
		Client: client, Name: name, ReplicaID: replicaID, MaxWait: maxWait, RetryInterval: retryInterval,
		MaxWaiters: maxWaiters, HeadWindow: headWindow, Metrics: registry, Logger: logger,
	})
	if err != nil {
		return nil, err
	}
	logger.Info("chat wait queue is cluster-wide", slog.Duration("max_wait", maxWait), slog.Int("max_waiters", maxWaiters))
	return q, nil
}

// buildWorkflowQueue returns the durable workflow queue, or nil when
// -workflow-queue-max-wait is zero. asynq gets its own Redis pool, sized for
// its workers, heartbeats and forwarders, so it does not starve rate limiting
// on the shared pool; the returned close releases it after the queue stopped.
//
// buildWorkflowQueue 返回持久工作流队列；-workflow-queue-max-wait 为零时返回 nil。asynq
// 使用自己的 Redis 连接池，按其 worker、心跳与转发器的需要设定大小，避免挤占共享池上的
// 限流；返回的 close 在队列停止之后释放它。
func buildWorkflowQueue(redisAddr string, shared *redis.Client, replicaID, name string, maxWait, retryInterval time.Duration, maxLength, concurrency int, registry *metrics.Registry, logger *slog.Logger) (*jobqueue.Queue, func(), error) {
	if maxWait <= 0 {
		return nil, func() {}, nil
	}
	concurrency = max(concurrency, 1)
	asynqRedis := redis.NewClient(&redis.Options{Addr: redisAddr, PoolSize: concurrency + 10,
		DialTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second})
	q, err := jobqueue.New(jobqueue.Config{
		Store: jobqueue.NewRedisStore(shared, name),
		Transport: jobqueue.NewAsynqTransport(jobqueue.AsynqConfig{
			Client: asynqRedis, Queue: name, Concurrency: concurrency, RetryInterval: retryInterval,
			ShutdownTimeout: jobqueue.ShutdownTimeout, Logger: logger,
		}),
		Classify:      httpapi.ClassifyQueuedSubmit,
		ReplicaID:     replicaID,
		MaxWait:       maxWait,
		MaxLength:     maxLength,
		RetryInterval: retryInterval,
		Metrics:       registry,
		Logger:        logger,
	})
	if err != nil {
		_ = asynqRedis.Close()
		return nil, nil, err
	}
	logger.Info("workflow queue is durable and cluster-wide",
		slog.String("queue", name), slog.Duration("max_wait", maxWait), slog.Int("max_length", maxLength), slog.Int("concurrency", concurrency))
	return q, func() { _ = asynqRedis.Close() }, nil
}

// loadSecretFile reads a bearer-token secret from path, trimmed of
// surrounding whitespace, or returns "" without error if path is empty — the
// caller treats that as "send no credential," not as a misconfiguration.
func loadSecretFile(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("cannot read " + path + ": " + err.Error())
	}
	return strings.TrimSpace(string(data)), nil
}

// The environment variables the deployment's artifact storage credentials
// are read from when their -xxx-file flag is not given.
//
// 部署存储凭据在没有给出对应 -xxx-file flag 时读取的环境变量。
const (
	artifactStorageS3AccessKeyIDEnv     = "AISW_ARTIFACT_STORAGE_S3_ACCESS_KEY_ID"
	artifactStorageS3SecretAccessKeyEnv = "AISW_ARTIFACT_STORAGE_S3_SECRET_ACCESS_KEY"
	artifactStorageWebDAVUsernameEnv    = "AISW_ARTIFACT_STORAGE_WEBDAV_USERNAME"
	artifactStorageWebDAVPasswordEnv    = "AISW_ARTIFACT_STORAGE_WEBDAV_PASSWORD"
)

// artifactStorageSecret reads one storage credential from path when it is
// given, else from the environment variable env, trimmed of surrounding
// whitespace either way.
//
// artifactStorageSecret 给了 path 时从文件读取一项存储凭据，否则从环境变量 env 读取；两种
// 情况都去掉首尾空白。
func artifactStorageSecret(path, env string) (string, error) {
	if path != "" {
		return loadSecretFile(path)
	}
	return strings.TrimSpace(os.Getenv(env)), nil
}

// buildArtifactStorage constructs the objectstore.Backend STATUS.md's P04
// artifact persistence uses, from -artifact-storage and its per-backend
// flags. kind == "" disables it — httpapi.Config.ArtifactStorage stays nil,
// and jobPersister reports artifact metadata exactly as it did before P04 —
// the same nil-degrades pattern every other optional dependency in this file
// follows.
//
// Secrets (the S3 key pair, the WebDAV credentials) are never flag values
// themselves, since a flag value is visible in a process listing. Each is
// read from its -xxx-file flag when one is given (this file's convention,
// see -registry-join-token-file), else from its environment variable
// (artifactStorageSecretEnv), as this file's other tokens are.
//
// buildArtifactStorage 依据 -artifact-storage 及其各后端子参数，构造
// STATUS.md P04 产物持久化所用的 objectstore.Backend。kind 为空时关闭它——
// httpapi.Config.ArtifactStorage 保持 nil，jobPersister 上报产物元数据的
// 方式与 P04 之前完全一致——与本文件里其余每一个可选依赖遵循的是同一种
// 「为 nil 时退化」模式。
//
// 密钥（S3 的一对 key、WebDAV 凭据）从不直接作为 flag 值，因为 flag 值在进程列表里
// 可见。给了对应的 -xxx-file 时从文件读取（本文件的约定，参见
// -registry-join-token-file），否则与本文件的其他令牌一样从环境变量读取
// （artifactStorageSecretEnv）。
func buildArtifactStorage(kind, localDir,
	s3Endpoint, s3Region, s3Bucket, s3Prefix string, s3PathStyle bool, s3AccessKeyIDFile, s3SecretAccessKeyFile string,
	webdavURL, webdavDir, webdavUsernameFile, webdavPasswordFile string,
) (objectstore.Backend, error) {
	if kind == "" {
		return nil, nil
	}
	cfg := objectstore.Config{Kind: kind}
	switch kind {
	case "local":
		cfg.Local = objectstore.LocalConfig{Dir: localDir}
	case "s3":
		accessKeyID, err := artifactStorageSecret(s3AccessKeyIDFile, artifactStorageS3AccessKeyIDEnv)
		if err != nil {
			return nil, err
		}
		secretAccessKey, err := artifactStorageSecret(s3SecretAccessKeyFile, artifactStorageS3SecretAccessKeyEnv)
		if err != nil {
			return nil, err
		}
		cfg.S3 = objectstore.S3Config{
			Endpoint:        s3Endpoint,
			Region:          s3Region,
			Bucket:          s3Bucket,
			Prefix:          s3Prefix,
			UsePathStyle:    s3PathStyle,
			AccessKeyID:     accessKeyID,
			SecretAccessKey: secretAccessKey,
		}
	case "webdav":
		username, err := artifactStorageSecret(webdavUsernameFile, artifactStorageWebDAVUsernameEnv)
		if err != nil {
			return nil, err
		}
		password, err := artifactStorageSecret(webdavPasswordFile, artifactStorageWebDAVPasswordEnv)
		if err != nil {
			return nil, err
		}
		cfg.WebDAV = objectstore.WebDAVConfig{URL: webdavURL, Dir: webdavDir, Username: username, Password: password}
	}
	return objectstore.New(cfg)
}

func splitCommaList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// tunnelCredentials builds the replica's mTLS configuration. All three files
// are required: a tunnel listener without client verification would
// authenticate nobody, since the server reads the node identity only from a
// verified certificate chain.
func tunnelCredentials(certFile, keyFile, clientCAFile string) (credentials.TransportCredentials, error) {
	if certFile == "" || keyFile == "" || clientCAFile == "" {
		return nil, errors.New("-tunnel-addr requires -tls-cert, -tls-key and -client-ca: without client verification no Agent can be authenticated")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	caPEM, err := os.ReadFile(clientCAFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("no certificate found in " + clientCAFile)
	}
	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
	}), nil
}
