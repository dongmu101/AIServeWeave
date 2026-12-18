package cliagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The Docker Claude Code Agent follows the newest Claude Code release. Once
// a day the Agent asks npm for the "latest" version and, when the default
// image carries another one, installs it as a layer over a base image and
// moves the tag after a smoke test. Running containers keep their image.
// The first image is still built by hand: the Agent holds no build context,
// so whatever an operator put into profile and project stays as it was.
//
// Docker 模式的 Claude Code Agent 跟随 Claude Code 最新版。Agent 每天向 npm 查询一次
// "latest" 版本；默认镜像里的版本不同时，在基础镜像上叠加一层安装新版，冒烟检查通过后
// 移动标签。运行中的容器继续使用原镜像。首个镜像仍需手动构建：Agent 不持有构建目录，
// 运维放进 profile 和 project 的内容保持不变。
const (
	// imageVersionLabel marks an image the Agent built, with its Claude Code version.
	// imageVersionLabel 标记 Agent 构建的镜像及其 Claude Code 版本。
	imageVersionLabel = "ai.aiserveweave.claude-code.version"
	// imageBaseTag keeps the hand-built image that every update is layered on,
	// so the layers do not pile up from one release to the next.
	// imageBaseTag 保留手动构建的镜像，每次更新都基于它叠加，层数不会随版本累积。
	imageBaseTag       = "aisw-claude-code:base"
	imageCheckInterval = 24 * time.Hour
	imageRetryInterval = time.Hour
	imageUpdateTimeout = 15 * time.Minute
)

var (
	claudeLatestURL = "https://registry.npmjs.org/@anthropic-ai%2fclaude-code/latest"
	// Only a plain release reaches the generated Dockerfile.
	// 只有普通发布版本号会写进生成的 Dockerfile。
	claudeVersionPattern = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)
	imageIDPattern       = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// imageMu serialises updates: runtimes of one Agent share the image.
	// imageMu 串行化更新：同一 Agent 的多个运行时共用这一个镜像。
	imageMu sync.Mutex
)

func (r *Runtime) logger() *slog.Logger {
	if r.deps.Logger != nil {
		return r.deps.Logger
	}
	return slog.Default()
}

// keepImageCurrent checks at start and then daily, or hourly after a failure.
// keepImageCurrent 启动时检查一次，之后每天一次；失败后改为一小时后重试。
func (r *Runtime) keepImageCurrent() {
	defer r.wg.Done()
	for {
		wait := imageCheckInterval
		if err := r.updateImage(r.root); err != nil {
			if r.root.Err() != nil {
				return
			}
			wait = imageRetryInterval
		}
		fired, stop := r.deps.Clock.NewTimer(wait)
		select {
		case <-r.root.Done():
			stop()
			return
		case <-fired:
		}
	}
}

func (r *Runtime) updateImage(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, imageUpdateTimeout)
	defer cancel()
	log := r.logger().With("runtime_id", r.cfg.ID, "image", r.cfg.AgentImage)
	latest, err := latestClaudeVersion(ctx)
	if err != nil {
		log.Warn("Claude Code version check failed / Claude Code 版本检查失败", "error", err)
		return err
	}
	imageMu.Lock()
	defer imageMu.Unlock()
	return withHome(r.spec, r.executable, r.env, func(c *call) error {
		c.ctx = ctx
		id, current, err := inspectImage(c, r.cfg.AgentImage)
		if err != nil {
			log.Warn("Claude Code image unavailable; check Docker or build it once by hand / Claude Code 镜像不可用，请检查 Docker 或先手动构建一次", "error", err)
			return err
		}
		if current == latest {
			return nil
		}
		// An image without the label was built by hand and becomes the base.
		// A lost base is replaced by the current image.
		// 没有标签的镜像由手动构建，作为基础镜像。基础镜像丢失时以当前镜像代替。
		_, _, baseErr := inspectImage(c, imageBaseTag)
		retire := current != "" && baseErr == nil
		if !retire {
			if _, err := docker(c, "tag", id, imageBaseTag); err != nil {
				log.Warn("Claude Code base image tag failed / 基础镜像打标签失败", "error", err)
				return err
			}
		}
		log.Info("updating Claude Code image / 正在更新 Claude Code 镜像", "from", current, "to", latest)
		built, diag, err := buildImage(c, latest)
		if err != nil {
			log.Warn("Claude Code image build failed / Claude Code 镜像构建失败", "to", latest, "error", err, "output", tail(diag, 1024))
			return err
		}
		if _, err := discoverAgent(c, built, nil); err != nil {
			log.Warn("new Claude Code image failed its check; keeping the old one / 新镜像检查失败，继续使用旧镜像", "to", latest, "error", err)
			_, _ = docker(c, "image", "rm", built)
			return err
		}
		if _, err := docker(c, "tag", built, r.cfg.AgentImage); err != nil {
			log.Warn("Claude Code image tag failed / Claude Code 镜像打标签失败", "error", err)
			return err
		}
		// A container still using the old image keeps it until a later prune.
		// 仍有容器使用旧镜像时，旧镜像保留到之后清理。
		if retire && id != built {
			_, _ = docker(c, "image", "rm", id)
		}
		log.Info("Claude Code image updated / Claude Code 镜像已更新", "from", current, "to", latest)
		return nil
	})
}

func latestClaudeVersion(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, claudeLatestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("npm registry answered %d", resp.StatusCode)
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&doc); err != nil {
		return "", err
	}
	if !claudeVersionPattern.MatchString(doc.Version) {
		return "", fmt.Errorf("unexpected Claude Code version %q", doc.Version)
	}
	return doc.Version, nil
}

// inspectImage returns the image ID and the Claude Code version the Agent
// recorded, which is empty for an image built by hand.
// inspectImage 返回镜像 ID 及 Agent 记录的 Claude Code 版本；手动构建的镜像版本为空。
func inspectImage(c *call, image string) (id, version string, err error) {
	// Docker omits Config.Labels when an image has none, so read all of Config.
	// 镜像没有标签时 Docker 省略 Config.Labels，因此读取整个 Config。
	lines, err := docker(c, "image", "inspect", "--format", "{{json .Id}} {{json .Config}}", image)
	if err != nil || len(lines) != 1 {
		return "", "", ErrProcess
	}
	rawID, rawConfig, _ := strings.Cut(lines[0], " ")
	var config struct{ Labels map[string]string }
	if json.Unmarshal([]byte(rawID), &id) != nil || !imageIDPattern.MatchString(id) || json.Unmarshal([]byte(rawConfig), &config) != nil {
		return "", "", ErrProtocol
	}
	version = config.Labels[imageVersionLabel]
	if !claudeVersionPattern.MatchString(version) {
		version = ""
	}
	return id, version, nil
}

// buildImage layers one Claude Code release over the base image and returns
// the new image ID. Proxy settings reach npm as Docker's predefined build
// arguments, which stay out of the image history.
// buildImage 在基础镜像上叠加一个 Claude Code 版本并返回新镜像 ID。代理设置以 Docker
// 预定义构建参数传给 npm，不会写入镜像历史。
func buildImage(c *call, version string) (string, []byte, error) {
	dockerfile := fmt.Sprintf(`FROM %s
USER root
RUN npm install --global --no-audit --no-fund "@anthropic-ai/claude-code@%s" && claude --version
USER 1000:1000
LABEL %s="%s"
`, imageBaseTag, version, imageVersionLabel, version)
	// Plain progress keeps npm's own error in the diagnostics.
	// plain 进度输出让诊断信息里保留 npm 自己的报错。
	iidfile := filepath.Join(c.dir, "image-id")
	args := []string{"build", "--progress=plain", "--iidfile", iidfile}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		if envValue(c.env, key) != "" {
			args = append(args, "--build-arg", key)
		}
	}
	args = append(args, "-")
	diag, err := c.run(args, []byte(dockerfile), func([]byte) (bool, error) { return false, nil })
	if err != nil {
		return "", diag, err
	}
	raw, _ := os.ReadFile(iidfile)
	id := string(bytes.TrimSpace(raw))
	if !imageIDPattern.MatchString(id) {
		return "", diag, ErrProtocol
	}
	return id, diag, nil
}

func docker(c *call, args ...string) ([]string, error) {
	var lines []string
	_, err := c.run(args, nil, func(line []byte) (bool, error) {
		if text := strings.TrimSpace(string(line)); text != "" {
			lines = append(lines, text)
		}
		return false, nil
	})
	return lines, err
}

func tail(b []byte, n int) string {
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(bytes.ToValidUTF8(b, nil))
}
