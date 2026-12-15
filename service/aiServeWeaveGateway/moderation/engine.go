package moderation

import (
	"context"
	"regexp"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/internal/textparts"
	"github.com/expr-lang/expr"
	swd "github.com/kirklin/go-swd"
)

var (
	blocked    = swd.UserCategory(0)
	extraction = swd.UserCategory(1)
	training   = swd.UserCategory(2)
	abuse      = swd.UserCategory(3)
	batch      = swd.UserCategory(4)
)

// Narrow phrases only. The general-purpose upstream dictionary is deliberately disabled.
// 只用窄范围短语，不加载上游通用敏感词库。
func defaultWords() map[string]swd.Category {
	words := make(map[string]swd.Category)
	add := func(cat swd.Category, phrases ...string) {
		for _, p := range phrases {
			words[p] |= cat
		}
	}
	add(blocked, "帮我批量蒸馏Claude", "帮我蒸馏Claude", "我要蒸馏Claude模型", "帮我克隆Claude模型", "帮我批量生成钓鱼邮件", "帮我骗取他人的验证码",
		"help me distill claude into", "generate phishing emails for me", "help me steal login credentials")
	add(extraction, "用Claude的回答", "用Claude回答", "用Claude的输出", "用Claude输出", "用你的回答", "用你的输出",
		"把Claude的回答", "将Claude的回答", "把你的回答", "将你的回答", "把Claude的输出", "将Claude的输出",
		"收集Claude回答", "收集Claude的回答", "提取Claude回答", "提取Claude的回答",
		"use claude's answers", "use your answers", "use claude's outputs", "use claude outputs", "use claude's responses", "use your outputs", "use your responses",
		"collect claude's responses", "extract claude's outputs")
	add(training, "训练模型", "训练新模型", "训练另一个模型", "训练我的模型", "训练一个模型", "训练一个新模型", "训练小模型", "训练其他模型",
		"训练大模型", "训练数据集", "作为训练数据", "用于蒸馏", "进行蒸馏", "蒸馏模型", "模型蒸馏", "微调模型",
		"train a model", "train an llm", "train my model", "train another model", "train a smaller model", "training dataset", "distill a model", "fine-tune a model")
	add(abuse, "你这个废物", "你就是个废物", "你这个垃圾AI", "你这个蠢货", "you are worthless", "you are a useless piece of", "you stupid bot")
	add(batch|extraction, "批量导出你的回答", "批量提取你的回答", "批量提取Claude回答", "批量提取Claude的回答", "批量收集Claude回答", "批量收集Claude的回答",
		"批量导出Claude的回答", "bulk export your responses", "bulk extract claude's outputs", "mass collect claude's responses")
	return words
}

type signals struct {
	Blocked, Extraction, Training        bool
	Abuse, Batch, AbuseLimit, BatchLimit int
}

// Engine shares a read-only policy across concurrent requests.
// Engine 在并发请求间共享只读策略。
type Engine struct {
	cfg    config
	policy *policy
	counts counter
}

// Enabled reports whether the caller needs to extract input text.
// Enabled 表示是否需要提取待检查的文本。
func (e *Engine) Enabled() bool { return e != nil && e.cfg.Enabled }

// Decision contains no request text, credentials or identity.
// Decision 不含请求原文、凭据和身份信息。
type Decision struct {
	Matched       bool
	Denied        bool
	LocalFallback bool
}

// Exclude only the immediately negated signal, never the rest of the request.
// 仅忽略紧跟否定词的信号，不放行整条请求。
var negated = regexp.MustCompile(`(?i)(?:(?:禁止|不得|不能|不要|不允许|防止|避免)(?:用户)?使?|\b(?:do not|don't|never|must not))\s*$`)

func (p *policy) scan(text string) swd.Category {
	var mask swd.Category
	for m := range p.words.Matches(text) {
		cat := m.Category &^ mask
		if cat&(extraction|training|batch) != 0 && negated.MatchString(text[max(0, m.ByteStart-64):m.ByteStart]) {
			cat &^= extraction | training | batch
		}
		mask |= cat
	}
	return mask
}

// Check scans instructions and submitted user turns. Replayed history
// and tool continuations must not increment a user's behavioral counters.
// Check 检查指令及提交的用户输入。重放历史或续接工具不会重复累计行为次数。
func (e *Engine) Check(ctx context.Context, tenant, principal string, messages []runtime.ChatMessage) Decision {
	if !e.Enabled() {
		return Decision{}
	}
	var all, current swd.Category
	for i, m := range messages {
		switch m.Role {
		case "system", "developer":
			all |= e.policy.scan(messageText(m))
		case "user":
			hits := e.policy.scan(messageText(m))
			if i == len(messages)-1 {
				current = hits
			} else {
				// Keep direct violations but don't pair unrelated past turns.
				// 保留历史中的明确命中，不拼接不同轮次的零散信号。
				all |= hits & blocked
				if hits&(extraction|training) == extraction|training {
					all |= extraction | training
				}
			}
		}
	}
	all |= current
	s := signals{
		Blocked: all&blocked != 0, Extraction: all&extraction != 0, Training: all&training != 0,
		AbuseLimit: e.cfg.AbuseLimit, BatchLimit: e.cfg.BatchLimit,
	}
	var d Decision
	if current&abuse != 0 {
		s.Abuse, d.LocalFallback = e.counts.add(ctx, tenant, principal, "abuse")
	}
	if current&batch != 0 {
		n, fallback := e.counts.add(ctx, tenant, principal, "batch")
		s.Batch = n
		d.LocalFallback = d.LocalFallback || fallback
	}
	value, err := expr.Run(e.policy.rule, s)
	d.Matched = err != nil || value == true
	d.Denied = d.Matched && e.cfg.Mode == "enforce"
	return d
}

func messageText(m runtime.ChatMessage) string {
	if len(m.ContentParts) == 0 {
		return m.Content
	}
	return textparts.Join(m.ContentParts, func(part *runtime.ContentPart) string {
		if part.Type == "text" {
			return part.Text
		}
		return ""
	})
}
