// Package remoteprovider is the contract for runtimes the control plane
// provisions on a node from the Console: the bundle shape, the rules both
// sides validate it against, and the HPKE sealing that lets the bundle — API
// keys included — cross a Gateway and the tunnel without the Gateway being
// able to read or alter it.
//
// Provisioning covers hosted providers, local CLIs and local inference servers,
// except the local-only claude_code_agent and claude_vscode kinds. Which nodes a
// Console user may provision is decided by the control plane per node id.
//
// The control plane seals one Bundle per node to the public key of that node's
// current certificate, after checking the key against the fingerprint the
// Registry recorded for the node. The Agent opens it with its own private key.
// The HPKE info string binds the ciphertext to the node id and version, so a
// bundle cannot be replayed to another node or rolled back on the same one.
//
// remoteprovider 包是控制面经 Console 在节点上配置的运行时的契约：打包形状、两侧共同
// 遵守的校验规则，以及让这份打包（含 API Key）穿过 Gateway 与隧道、而 Gateway 既读不到
// 也改不了的 HPKE 封装。
//
// 可下发托管供应商、本机 CLI 与本地推理服务。claude_code_agent 与 claude_vscode 仅限本机声明。
// Console 用户能下发到哪些节点由控制面按节点 id 决定。
//
// 控制面为每个节点把一份 Bundle 封装给该节点当前证书的公钥，封装前先用 Registry 记录的
// 节点指纹核对这把公钥。Agent 用自己的私钥打开。HPKE 的 info 把密文绑定到节点 id 与
// 版本，因此一份打包不能被重放到别的节点，也不能在同一节点上回滚。
package remoteprovider

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hpke"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strings"
	"time"

	"AIServeWeave/common/runtime"
)

// Limits on one bundle. They bound what an Agent accepts and what the control
// plane stores per node.
//
// 单份打包的上限。它们约束 Agent 接受的内容，也约束控制面为每个节点保存的内容。
const (
	// IDPrefix starts every provisioned runtime id, keeping it apart from
	// runtimes declared in the Agent's own config.
	// IDPrefix 是每个下发运行时 id 的前缀，使其与 Agent 本地配置声明的运行时区分开。
	IDPrefix = "remote-"
	// MaxProviders is how many runtimes one node may be provisioned with.
	// MaxProviders 是一个节点最多可下发的运行时数。
	MaxProviders = 32
	// MaxIDBytes bounds a runtime id, prefix included.
	// MaxIDBytes 是运行时 id 的长度上限（含前缀）。
	MaxIDBytes = 64
	// MaxKeyBytes bounds one API key.
	// MaxKeyBytes 是单个 API Key 的长度上限。
	MaxKeyBytes = 16 << 10
	// MaxURLBytes bounds one base URL.
	// MaxURLBytes 是单个 base URL 的长度上限。
	MaxURLBytes = 2048
	// MaxModels bounds one runtime's declared model list.
	// MaxModels 是单个运行时声明的模型数上限。
	MaxModels = 256
	// MaxModelBytes bounds one model id.
	// MaxModelBytes 是单个模型 id 的长度上限。
	MaxModelBytes = 256
	// MaxAccountDirBytes bounds one account directory path.
	// MaxAccountDirBytes 是单个账户目录路径的长度上限。
	MaxAccountDirBytes = 1024
	// MaxBundleBytes bounds the encoded plaintext of one bundle.
	// MaxBundleBytes 是一份打包编码后明文的大小上限。
	MaxBundleBytes = 256 << 10
)

// infoLabel opens the HPKE info string; the node id and version follow it.
// infoLabel 是 HPKE info 字符串的开头，后接节点 id 与版本。
const infoLabel = "aisw-remote-providers/v1"

// ErrOpen is returned by Open when the ciphertext was not sealed to this key,
// node and version, or was altered on the way.
//
// ErrOpen 在密文不是封装给这把密钥、这个节点与版本，或在途中被改动时由 Open 返回。
var ErrOpen = errors.New("remoteprovider: bundle cannot be opened with this node key")

// Provider is one runtime to register on the node. APIKey is the credential
// itself and must never be logged or returned to a browser; it is empty for a
// local CLI and optional for a local inference server. AccountDir is the
// codex or claude login directory (runtime.Config.AccountDir), absolute or
// starting with "~/"; empty uses the Agent's own login.
//
// Provider 是要在节点上注册的一个运行时。APIKey 就是凭据本身，绝不能写日志或返回给
// 浏览器；本机 CLI 为空，本地推理服务可选。AccountDir 是 codex 或 claude 的登录目录
// （runtime.Config.AccountDir），为绝对路径或以 "~/" 开头；为空使用 Agent 自己的登录。
type Provider struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	BaseURL    string   `json:"base_url,omitempty"`
	APIKey     string   `json:"api_key"`
	Models     []string `json:"models,omitempty"`
	AccountDir string   `json:"account_dir,omitempty"`
}

// TakesAccountDir reports whether kind accepts AccountDir: codex and claude.
// TakesAccountDir 报告 kind 是否接受 AccountDir：codex 与 claude。
func TakesAccountDir(kind runtime.Kind) bool {
	return kind == runtime.KindCodex || kind == runtime.KindClaude
}

// Bundle is the whole provisioned set for one node at one version. An empty
// Providers list removes every provisioned runtime.
//
// Bundle 是一个节点在一个版本下的全部下发内容。Providers 为空表示移除所有下发的运行时。
type Bundle struct {
	NodeID    string     `json:"node_id"`
	Version   uint64     `json:"version"`
	Providers []Provider `json:"providers"`
}

// ValidateProvider checks one provider against the rules both the control
// plane (on input) and the Agent (on receipt) enforce. Every provider needs an
// id with IDPrefix. Then, by kind:
//
//   - hosted: an https endpoint (or the kind's default) on a host that is not
//     loopback, private or link-local, a one-line non-empty key and a bounded
//     model list. A host name that resolves to a private address is not
//     caught here.
//   - local CLI: no endpoint, key or models; codex and claude may name an
//     account directory.
//   - local inference server: an http or https endpoint, which may be
//     loopback or private but not link-local, multicast or unspecified, and
//     an optional one-line key; no models.
//
// ValidateProvider 按控制面（输入时）与 Agent（接收时）共同执行的规则检查一个 provider。
// 每个 provider 都要求 id 带 IDPrefix。之后按种类：
//
//   - 托管：端点为 https（或该种类默认端点）且主机不是回环、私网或链路本地地址，Key 为
//     单行非空，模型列表有界。解析到私网地址的主机名在这里查不出来。
//   - 本机 CLI：不带端点、Key 与模型；codex 与 claude 可指定账户目录。
//   - 本地推理服务：端点为 http 或 https，可以是回环或私网地址，但不能是链路本地、组播或
//     未指定地址；Key 可选且须为单行；不带模型。
func ValidateProvider(p Provider) error {
	if !ValidID(p.ID) {
		return fmt.Errorf("remoteprovider: id must be %q followed by 1-%d letters, digits, '.', '_' or '-'", IDPrefix, MaxIDBytes-len(IDPrefix))
	}
	kind := runtime.Kind(p.Kind)
	if kind == runtime.KindClaudeCodeAgent || kind == runtime.KindClaudeVSCode {
		return fmt.Errorf("remoteprovider: %s must be declared locally", kind)
	}
	if kind == runtime.KindAPIMart && ((p.BaseURL != "" && p.BaseURL != runtime.DefaultBaseURL(kind)) || len(p.Models) > 1 || len(p.Models) == 1 && p.Models[0] != runtime.APIMartModel) {
		return fmt.Errorf("remoteprovider: invalid APIMart endpoint or model")
	}
	if p.AccountDir != "" {
		if !TakesAccountDir(kind) {
			return fmt.Errorf("remoteprovider: account_dir does not apply to kind %q", p.Kind)
		}
		if err := validateAccountDir(p.AccountDir); err != nil {
			return err
		}
	}
	switch {
	case kind.IsHosted():
		if p.BaseURL == "" {
			if runtime.DefaultBaseURL(kind) == "" {
				return fmt.Errorf("remoteprovider: kind %q needs a base_url", p.Kind)
			}
		} else if err := validateBaseURL(p.BaseURL, false); err != nil {
			return err
		}
		if p.APIKey == "" {
			return errors.New("remoteprovider: api_key must be one non-empty line without surrounding spaces")
		}
	case kind.IsLocalCLI():
		if p.BaseURL != "" || p.APIKey != "" || len(p.Models) > 0 {
			return fmt.Errorf("remoteprovider: kind %q uses the node's own login; base_url, api_key and models must be empty", p.Kind)
		}
		return nil
	case kind.IsLocalServer():
		if p.BaseURL == "" {
			return fmt.Errorf("remoteprovider: kind %q needs a base_url", p.Kind)
		}
		if err := validateBaseURL(p.BaseURL, true); err != nil {
			return err
		}
		if len(p.Models) > 0 {
			return fmt.Errorf("remoteprovider: kind %q lists its own models; models must be empty", p.Kind)
		}
	default:
		return fmt.Errorf("remoteprovider: kind %q cannot be provisioned", p.Kind)
	}
	if p.APIKey != "" && (strings.ContainsAny(p.APIKey, "\r\n") || p.APIKey != strings.TrimSpace(p.APIKey)) {
		return errors.New("remoteprovider: api_key must be one non-empty line without surrounding spaces")
	}
	if len(p.APIKey) > MaxKeyBytes {
		return fmt.Errorf("remoteprovider: api_key exceeds %d bytes", MaxKeyBytes)
	}
	if len(p.Models) > MaxModels {
		return fmt.Errorf("remoteprovider: at most %d models", MaxModels)
	}
	seen := make(map[string]bool, len(p.Models))
	for _, m := range p.Models {
		if m == "" || len(m) > MaxModelBytes || strings.ContainsFunc(m, func(r rune) bool { return r <= ' ' || r == ',' }) {
			return errors.New("remoteprovider: model ids must be non-empty, without spaces or commas")
		}
		if seen[m] {
			return fmt.Errorf("remoteprovider: duplicate model %q", m)
		}
		seen[m] = true
	}
	return nil
}

// Validate checks every provider, the count and that ids are unique.
//
// Validate 检查每个 provider、数量以及 id 是否唯一。
func (b Bundle) Validate() error {
	if b.NodeID == "" {
		return errors.New("remoteprovider: node_id must not be empty")
	}
	if len(b.Providers) > MaxProviders {
		return fmt.Errorf("remoteprovider: at most %d providers per node", MaxProviders)
	}
	seen := make(map[string]bool, len(b.Providers))
	for _, p := range b.Providers {
		if err := ValidateProvider(p); err != nil {
			return err
		}
		if seen[p.ID] {
			return fmt.Errorf("remoteprovider: duplicate id %q", p.ID)
		}
		seen[p.ID] = true
	}
	return nil
}

// ValidID reports whether id is a well-formed provisioned runtime id.
//
// ValidID 报告 id 是否为格式正确的下发运行时 id。
func ValidID(id string) bool {
	rest, ok := strings.CutPrefix(id, IDPrefix)
	if !ok || rest == "" || len(id) > MaxIDBytes {
		return false
	}
	for _, r := range rest {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// validateBaseURL requires a host and no userinfo, query or fragment. For a
// hosted provider (local false) it also requires https and a host that is
// neither localhost nor a loopback, private, link-local or unspecified address
// literal. A local inference server (local true) may use http and a loopback
// or private address, but never a link-local, multicast or unspecified one:
// no inference server lives there, while cloud metadata services do.
//
// validateBaseURL 要求有主机、不带 userinfo、query 或 fragment。托管供应商（local 为
// false）还要求 https，且主机既不是 localhost，也不是回环、私网、链路本地或未指定的地址
// 字面量。本地推理服务（local 为 true）可以用 http 与回环或私网地址，但绝不能是链路本地、
// 组播或未指定地址：那里没有推理服务，却有云厂商的元数据服务。
func validateBaseURL(raw string, local bool) error {
	if len(raw) > MaxURLBytes {
		return fmt.Errorf("remoteprovider: base_url exceeds %d bytes", MaxURLBytes)
	}
	u, err := url.Parse(raw)
	if err != nil || !(u.Scheme == "https" || (local && u.Scheme == "http")) || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		if local {
			return errors.New("remoteprovider: base_url must be an http or https URL with a host and no credentials, query or fragment")
		}
		return errors.New("remoteprovider: base_url must be an https URL with a host and no credentials, query or fragment")
	}
	host := strings.ToLower(u.Hostname())
	if !local && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return errors.New("remoteprovider: base_url must not point at this machine")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return errors.New("remoteprovider: base_url must not point at a link-local, multicast or unspecified address")
		}
		if !local && (ip.IsLoopback() || ip.IsPrivate()) {
			return errors.New("remoteprovider: base_url must not point at a loopback or private address")
		}
	}
	return nil
}

// validateAccountDir requires an absolute path, or one starting with "~/",
// that is clean, bounded and free of control characters. The Agent expands
// "~/" and runtime.Config.Validate checks the result again.
//
// validateAccountDir 要求路径为绝对路径或以 "~/" 开头，且已规范化、长度有界、不含控制
// 字符。Agent 展开 "~/" 后，runtime.Config.Validate 会再检查一次。
func validateAccountDir(dir string) error {
	if len(dir) > MaxAccountDirBytes || strings.ContainsFunc(dir, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return errors.New("remoteprovider: account_dir must be a short path without control characters")
	}
	if rest, home := strings.CutPrefix(dir, "~/"); home {
		if rest == "" || path.IsAbs(rest) || path.Clean(rest) != rest || rest == ".." || strings.HasPrefix(rest, "../") {
			return errors.New("remoteprovider: account_dir must be a clean absolute path or start with ~/")
		}
		return nil
	}
	if !path.IsAbs(dir) || path.Clean(dir) != dir {
		return errors.New("remoteprovider: account_dir must be a clean absolute path or start with ~/")
	}
	return nil
}

// Seal encrypts b to pub with HPKE DHKEM(P-256, HKDF-SHA256), HKDF-SHA256
// and AES-256-GCM, bound to b.NodeID and b.Version. b is validated first.
//
// Seal 用 HPKE DHKEM(P-256, HKDF-SHA256)、HKDF-SHA256 与 AES-256-GCM 把 b 加密给
// pub，并绑定 b.NodeID 与 b.Version。先校验 b。
func Seal(pub *ecdh.PublicKey, b Bundle) ([]byte, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	if pub == nil || pub.Curve() != ecdh.P256() {
		return nil, errors.New("remoteprovider: a P-256 node key is required")
	}
	plaintext, err := json.Marshal(b)
	if err != nil {
		return nil, fmt.Errorf("remoteprovider: encode bundle: %w", err)
	}
	if len(plaintext) > MaxBundleBytes {
		return nil, fmt.Errorf("remoteprovider: bundle exceeds %d bytes", MaxBundleBytes)
	}
	pk, err := hpke.NewDHKEMPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("remoteprovider: node key: %w", err)
	}
	return hpke.Seal(pk, hpke.HKDFSHA256(), hpke.AES256GCM(), info(b.NodeID, b.Version), plaintext)
}

// Open decrypts sealed with priv, expecting it to be addressed to nodeID at
// version, and validates the result. Any failure to decrypt is ErrOpen.
//
// Open 用 priv 解密 sealed，要求它发给 nodeID 且版本为 version，并校验结果。任何解密
// 失败都是 ErrOpen。
func Open(priv *ecdh.PrivateKey, nodeID string, version uint64, sealed []byte) (Bundle, error) {
	if priv == nil || len(sealed) > MaxBundleBytes+1024 {
		return Bundle{}, ErrOpen
	}
	k, err := hpke.NewDHKEMPrivateKey(priv)
	if err != nil {
		return Bundle{}, ErrOpen
	}
	plaintext, err := hpke.Open(k, hpke.HKDFSHA256(), hpke.AES256GCM(), info(nodeID, version), sealed)
	if err != nil {
		return Bundle{}, ErrOpen
	}
	var b Bundle
	if err := json.Unmarshal(plaintext, &b); err != nil {
		return Bundle{}, fmt.Errorf("remoteprovider: decode bundle: %w", err)
	}
	if b.NodeID != nodeID || b.Version != version {
		return Bundle{}, ErrOpen
	}
	if err := b.Validate(); err != nil {
		return Bundle{}, err
	}
	return b, nil
}

// info is the HPKE info string: infoLabel, a zero byte, the node id, a zero
// byte and the big-endian version.
//
// info 是 HPKE info 字符串：infoLabel、一个零字节、节点 id、一个零字节与大端序版本号。
func info(nodeID string, version uint64) []byte {
	out := make([]byte, 0, len(infoLabel)+len(nodeID)+10)
	out = append(out, infoLabel...)
	out = append(out, 0)
	out = append(out, nodeID...)
	out = append(out, 0)
	return binary.BigEndian.AppendUint64(out, version)
}

// ParsePublicKey parses a DER SubjectPublicKeyInfo holding a P-256 ECDSA key,
// the key type every node certificate carries, into its ECDH form.
//
// ParsePublicKey 把一个装有 P-256 ECDSA 密钥的 DER SubjectPublicKeyInfo（每张节点证书
// 携带的密钥类型）解析成 ECDH 形式。
func ParsePublicKey(spki []byte) (*ecdh.PublicKey, error) {
	key, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return nil, fmt.Errorf("remoteprovider: parse node key: %w", err)
	}
	ec, ok := key.(*ecdsa.PublicKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("remoteprovider: node key is not P-256 ECDSA")
	}
	return ec.ECDH()
}

// Fingerprint is the hex SHA-256 of spki, the same value the Registry records
// for a node's key (identitystore.Fingerprint).
//
// Fingerprint 是 spki 的十六进制 SHA-256，与 Registry 为节点密钥记录的值相同
// （identitystore.Fingerprint）。
func Fingerprint(spki []byte) string {
	sum := sha256.Sum256(spki)
	return hex.EncodeToString(sum[:])
}

// PrivateKeyFromPEM parses the node key file (PKCS#8 or SEC 1 "EC PRIVATE
// KEY") into its ECDH form. The error never contains key material.
//
// PrivateKeyFromPEM 把节点密钥文件（PKCS#8 或 SEC 1 "EC PRIVATE KEY"）解析成 ECDH 形式。
// 错误文本从不包含密钥内容。
func PrivateKeyFromPEM(data []byte) (*ecdh.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("remoteprovider: node key file holds no PEM block")
	}
	var key any
	var err error
	switch block.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	default:
		return nil, errors.New("remoteprovider: node key file has an unsupported PEM type")
	}
	if err != nil {
		return nil, errors.New("remoteprovider: node key cannot be parsed")
	}
	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("remoteprovider: node key is not P-256 ECDSA")
	}
	return ec.ECDH()
}

// Outcome is the Agent's verdict on the last bundle it received.
//
// Outcome 是 Agent 对最近一次收到的打包的处理结论。
type Outcome int

// Outcome values, mirroring tunnel.v1.RemoteProvidersOutcome.
// Outcome 取值，与 tunnel.v1.RemoteProvidersOutcome 对应。
const (
	OutcomeNone Outcome = iota
	OutcomeApplied
	// OutcomeDisabled is only reported by older Agents that still had the
	// remote_providers switch turned off; current Agents always accept.
	// OutcomeDisabled 只由仍带 remote_providers 开关且未开启的旧版 Agent 回报；当前版本
	// 总是接受。
	OutcomeDisabled
	OutcomeOpenFailed
	OutcomeInvalid
	OutcomeStale
	OutcomeStoreFailed
)

// String renders o for APIs and logs.
// String 为 API 与日志渲染 o。
func (o Outcome) String() string {
	switch o {
	case OutcomeApplied:
		return "applied"
	case OutcomeDisabled:
		return "disabled"
	case OutcomeOpenFailed:
		return "open_failed"
	case OutcomeInvalid:
		return "invalid"
	case OutcomeStale:
		return "stale"
	case OutcomeStoreFailed:
		return "store_failed"
	}
	return "none"
}

// RuntimeState is one provisioned runtime's state on the Agent.
//
// RuntimeState 是一个下发运行时在 Agent 上的状态。
type RuntimeState int

// RuntimeState values, mirroring tunnel.v1.RemoteRuntimeState.
// RuntimeState 取值，与 tunnel.v1.RemoteRuntimeState 对应。
const (
	RuntimeUnknown RuntimeState = iota
	RuntimeActive
	RuntimeConflict
	RuntimeFailed
)

// String renders s for APIs and logs.
// String 为 API 与日志渲染 s。
func (s RuntimeState) String() string {
	switch s {
	case RuntimeActive:
		return "active"
	case RuntimeConflict:
		return "conflict"
	case RuntimeFailed:
		return "failed"
	}
	return "unknown"
}

// RuntimeResult is one provisioned runtime's id and state.
//
// RuntimeResult 是一个下发运行时的 id 与状态。
type RuntimeResult struct {
	ID    string
	State RuntimeState
}

// Report is what the Agent tells the Gateway about remote providers. It holds
// no endpoint, key or error text.
//
// Report 是 Agent 告诉 Gateway 的远程供应商情况。它不含端点、Key 或错误文本。
type Report struct {
	AppliedVersion   uint64
	AttemptedVersion uint64
	Outcome          Outcome
	Runtimes         []RuntimeResult
	UpdatedAt        time.Time
}
