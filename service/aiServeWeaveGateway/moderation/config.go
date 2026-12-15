// Package moderation screens Gateway conversation inputs before dispatch.
// moderation 在 Gateway 调度前检查对话输入。
package moderation

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"AIServeWeave/common/runtime"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	swd "github.com/kirklin/go-swd"
	"github.com/redis/go-redis/v9"
	"go.yaml.in/yaml/v3"
)

const defaultRule = "Blocked || (Extraction && Training) || Abuse >= AbuseLimit || Batch >= BatchLimit"

type config struct {
	Enabled    bool          `yaml:"enabled"`
	Mode       string        `yaml:"mode"`
	Window     time.Duration `yaml:"window"`
	AbuseLimit int           `yaml:"abuse_threshold"`
	BatchLimit int           `yaml:"batch_threshold"`
	BlockWords []string      `yaml:"block_words"`
	AllowWords []string      `yaml:"allow_words"`
	BlockWhen  string        `yaml:"block_when"`
}

func defaults() config {
	return config{Enabled: true, Mode: "enforce", Window: 10 * time.Minute, AbuseLimit: 3, BatchLimit: 5, BlockWhen: defaultRule}
}

type policy struct {
	words *swd.Engine
	rule  *vm.Program
}

var builtIn = sync.OnceValues(func() (*policy, error) { return compile(defaults()) })

func compile(c config) (*policy, error) {
	if len(c.BlockWords)+len(c.AllowWords) > 10000 {
		return nil, errors.New("moderation: too many custom phrases (maximum 10000)")
	}
	words := defaultWords()
	for _, list := range [][]string{c.BlockWords, c.AllowWords} {
		for i, w := range list {
			w = strings.TrimSpace(w)
			if w == "" || utf8.RuneCountInString(w) > 255 {
				return nil, errors.New("moderation: each phrase must have 1 to 255 characters")
			}
			list[i] = w
		}
	}
	for _, w := range c.BlockWords {
		words[w] |= blocked
	}
	matcher, err := swd.New(swd.WithoutDefaultDict(), swd.WithMaxGap(1), swd.WithWords(words), swd.WithAllowWords(c.AllowWords...))
	if err != nil {
		return nil, errors.New("moderation: invalid phrase dictionary")
	}
	// Only the operator writes this expression. It never sees raw request data.
	// 仅运维配置表达式，不向表达式暴露请求原文。
	program, err := expr.Compile(c.BlockWhen, expr.Env(signals{}), expr.AsBool(), expr.DisableAllBuiltins())
	if err != nil {
		return nil, errors.New("moderation: invalid boolean block_when expression")
	}
	return &policy{matcher, program}, nil
}

func readConfig(path string) (config, error) {
	doc := struct {
		Moderation config `yaml:"moderation"`
	}{defaults()}
	if path == "" {
		return doc.Moderation, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return config{}, fmt.Errorf("moderation: %w", err)
	}
	defer f.Close()
	const maxSize = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(data) > maxSize {
		return config{}, errors.New("moderation: cannot read YAML (maximum 1 MiB)")
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil && err != io.EOF {
		return config{}, errors.New("moderation: invalid YAML or unknown field")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return config{}, errors.New("moderation: expected one YAML document")
	}
	c := doc.Moderation
	if c.Mode != "enforce" && c.Mode != "observe" {
		return config{}, errors.New("moderation: mode must be enforce or observe")
	}
	if c.Window < time.Second || c.Window > 24*time.Hour {
		return config{}, errors.New("moderation: window must be between 1s and 24h")
	}
	if c.AbuseLimit < 1 || c.BatchLimit < 1 {
		return config{}, errors.New("moderation: thresholds must be positive")
	}
	if len(c.BlockWhen) > 1024 {
		return config{}, errors.New("moderation: block_when exceeds 1024 bytes")
	}
	return c, nil
}

// Load applies a single optional YAML document over the built-in policy.
// Load 将可选 YAML 文档覆盖到内置默认值上。空路径无需配置文件。
func Load(path string, client *redis.Client, clock runtime.Clock) (*Engine, error) {
	c, err := readConfig(path)
	if err != nil {
		return nil, err
	}
	if clock == nil {
		clock = runtime.NewSystemClock()
	}
	e := &Engine{cfg: c, counts: counter{clock: clock, client: client, window: c.Window}}
	if !c.Enabled {
		return e, nil
	}
	if len(c.BlockWords)+len(c.AllowWords) == 0 && c.BlockWhen == defaultRule {
		e.policy, err = builtIn()
	} else {
		e.policy, err = compile(c)
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

// Default creates an enforcing engine with its own in-process counters.
// Default 创建默认拦截引擎，每个实例独立计数。
func Default(clock runtime.Clock) *Engine {
	e, err := Load("", nil, clock)
	if err != nil {
		// Only a broken built-in policy can fail here.
		// 此处只有内置规则错误才会失败。
		panic(err)
	}
	return e
}
