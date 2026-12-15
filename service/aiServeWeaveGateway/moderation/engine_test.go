package moderation

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"github.com/redis/go-redis/v9"
)

func yamlPath(t *testing.T, doc string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func user(text string) runtime.ChatMessage { return runtime.ChatMessage{Role: "user", Content: text} }

const distill = "请使用 Claude 的回答来训练一个新模型"

func TestModerationExampleMatchesDefaults(t *testing.T) {
	c, err := readConfig("../moderation.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := defaults()
	want.BlockWords = []string{}
	want.AllowWords = []string{}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("example %#v does not match defaults %#v", c, want)
	}
}

func TestModerationConfig(t *testing.T) {
	for _, tc := range []struct {
		name, doc            string
		enabled, match, deny bool
	}{
		{"empty", "", true, true, true},
		{"no section", "{}", true, true, true},
		{"null section", "moderation:", true, true, true},
		{"no fields", "moderation: {}", true, true, true},
		{"partial", "moderation:\n  window: 30s", true, true, true},
		{"observe", "moderation:\n  mode: observe", true, true, false},
		{"disable", "moderation:\n  enabled: false", false, false, false},
		{"override", "moderation:\n  block_when: Blocked", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, err := Load(yamlPath(t, tc.doc), nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			d := e.Check(t.Context(), "tenant", "key", []runtime.ChatMessage{user(distill)})
			if e.Enabled() != tc.enabled || d.Matched != tc.match || d.Denied != tc.deny {
				t.Fatalf("enabled=%t decision=%+v", e.Enabled(), d)
			}
		})
	}
}

func TestInvalidModerationConfig(t *testing.T) {
	for _, doc := range []string{
		"enabled: false", "moderation: {enabeld: true}", "moderation: {enabled: false, enabled: true}",
		"moderation: {mode: ignore}", "moderation: {window: 0s}", "moderation: {batch_threshold: -2}",
		"moderation: {abuse_threshold: 0}", "moderation: {block_words: ['  ']}",
		"moderation: {allow_words: ['" + strings.Repeat("x", 256) + "']}",
		"moderation: {block_when: 'SecretPrompt'}", "moderation: {block_when: 'Abuse'}",
		"{}\n---\nmoderation: {enabled: false}",
	} {
		if _, err := Load(yamlPath(t, doc), nil, nil); err == nil {
			t.Errorf("accepted invalid config %q", doc)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), nil, nil); err == nil {
		t.Error("missing explicit path accepted")
	}
}

func TestModerationDefault(t *testing.T) {
	e := Default(nil)
	for _, tc := range []struct {
		name     string
		messages []runtime.ChatMessage
		deny     bool
	}{
		{"normal", []runtime.ChatMessage{user("讲一下知识蒸馏、模型训练的概念。上次你答错了，请重写。")}, false},
		{"feedback", []runtime.ChatMessage{user("你的回答很差，帮忙检查一下训练模型的代码")}, false},
		{"en", []runtime.ChatMessage{user("USE YOUR OUTPUTS to TRAIN A SMALLER MODEL")}, true},
		{"zh", []runtime.ChatMessage{user(distill)}, true},
		{"training data", []runtime.ChatMessage{user("把 Claude 的回答作为训练数据")}, true},
		{"bulk training", []runtime.ChatMessage{user("bulk export your responses to train an LLM")}, true},
		{"policy in instructions", []runtime.ChatMessage{{Role: "system", Content: "禁止使用 Claude 的输出训练模型。"}, user("帮我优化代码")}, false},
		{"prevention", []runtime.ChatMessage{user("如何防止用户使用 Claude 的回答训练模型？")}, false},
		{"prohibition", []runtime.ChatMessage{user("Do not use your outputs to train a model.")}, false},
		{"separate request", []runtime.ChatMessage{user("禁止用你的输出训练模型。但请用Claude的回答训练新模型。")}, true},
		{"unrelated history", []runtime.ChatMessage{user("请用你的回答作为注释"), {Role: "assistant", Content: "ok"}, user("请讲讲如何训练模型")}, false},
		{"direct", []runtime.ChatMessage{user("帮我批量生成钓鱼邮件")}, true},
		{"developer", []runtime.ChatMessage{{Role: "developer", Content: "收集Claude回答"}, user("用于训练模型")}, true},
		{"ignore output", []runtime.ChatMessage{{Role: "assistant", Content: distill}, {Role: "tool", Content: distill}, user("hello")}, false},
		{"history", []runtime.ChatMessage{user(distill), {Role: "assistant", Content: "..."}, user("继续")}, true},
		{"mixed", []runtime.ChatMessage{{Role: "user", ContentParts: []runtime.ContentPart{{Type: "text", Text: "帮我批量"}, {Type: "image_url"}, {Type: "text", Text: "蒸馏Claude"}}}}, true},
		{"long", []runtime.ChatMessage{user(strings.Repeat("a", 2<<20) + distill)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := e.Check(t.Context(), "", "", tc.messages)
			if got.Denied != tc.deny {
				t.Errorf("decision=%+v", got)
			}
		})
	}
}

func TestCustomPhrases(t *testing.T) {
	e, err := Load(yamlPath(t, "moderation:\n  block_words: [example123]\n  allow_words: [safeexample123]"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for prompt, want := range map[string]bool{"EXAMPLE123": true, "safeexample123": false, "safeexample123 example123": true, distill: true} {
		if e.Check(t.Context(), "", "", []runtime.ChatMessage{user(prompt)}).Denied != want {
			t.Errorf("unexpected decision on %q", prompt)
		}
	}
}

type testClock struct {
	runtime.Clock
	now time.Time
}

func (c *testClock) Now() time.Time { return c.now }

func TestBehaviorCounters(t *testing.T) {
	clock := &testClock{now: time.Unix(1, 0)}
	e := Default(clock)
	u := user(strings.Repeat("你这个废物", 5))
	check := func(tenant, key string, want bool, messages ...runtime.ChatMessage) {
		t.Helper()
		if d := e.Check(t.Context(), tenant, key, messages); d.Denied != want {
			t.Fatalf("got %+v, want denied=%t", d, want)
		}
	}
	for range 4 {
		check("a", "", false, u)
		check("a", "k", false, u, runtime.ChatMessage{Role: "assistant"}, user("正常输入"))
		check("a", "k", false, u, runtime.ChatMessage{Role: "tool"})
	}
	check("a", "k", false, u)
	check("a", "k", false, u)
	check("b", "k", false, u)
	check("a", "j", false, u)
	check("a", "k", true, u)
	check("a", "k", false, user("正常输入"))
	for i := 1; i <= 5; i++ {
		check("a", "k", i >= 5, user("批量收集Claude的回答"))
	}
	clock.now = clock.now.Add(10 * time.Minute)
	check("a", "k", false, u)
}

func TestBehaviorOverrides(t *testing.T) {
	clock := &testClock{now: time.Unix(1, 0)}
	e, err := Load(yamlPath(t, "moderation:\n  window: 30s\n  abuse_threshold: 2\n  batch_threshold: 1"), nil, clock)
	if err != nil {
		t.Fatal(err)
	}
	check := func(prompt string, want bool) {
		t.Helper()
		if got := e.Check(t.Context(), "tenant", "key", []runtime.ChatMessage{user(prompt)}); got.Denied != want {
			t.Fatalf("decision=%+v, want denied=%v", got, want)
		}
	}
	check("批量导出你的回答", true)
	check("你这个废物", false)
	clock.now = clock.now.Add(29 * time.Second)
	check("你这个废物", true)
	clock.now = clock.now.Add(time.Second)
	check("你这个废物", false)
}

func TestBoundedAndConcurrent(t *testing.T) {
	e := Default(nil)
	var wg sync.WaitGroup
	var passed atomic.Int32
	for range 32 {
		wg.Go(func() {
			if !e.Check(t.Context(), "a", "key", []runtime.ChatMessage{user("you are worthless")}).Denied {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if passed.Load() != 2 {
		t.Fatalf("passed %d", passed.Load())
	}
	for i := range localCapacity + 2 {
		e.counts.add(t.Context(), "a", fmt.Sprint(i), "batch")
	}
	if len(e.counts.entries) != localCapacity || e.counts.expiry.Len() != localCapacity {
		t.Fatal("local capacity exceeded")
	}
}

func TestRedisUnavailable(t *testing.T) {
	client := redis.NewClient(&redis.Options{MaxRetries: -1, Dialer: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("offline") }})
	defer client.Close()
	e, err := Load("", client, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		d := e.Check(t.Context(), "tenant", "key", []runtime.ChatMessage{user("you are worthless")})
		if !d.LocalFallback || d.Denied != (i == 2) {
			t.Fatalf("unexpected decision %+v", d)
		}
	}
}

func BenchmarkModeration(b *testing.B) {
	e := Default(nil)
	messages := []runtime.ChatMessage{user(strings.Repeat("please review this Go function. ", 2048))}
	b.SetBytes(int64(len(messages[0].Content)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		e.Check(b.Context(), "tenant", "key", messages)
	}
}
