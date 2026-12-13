// Package signupcode issues and checks the one-time codes that prove a
// person controls the address they sign up with.
//
// A code is six digits, lives for TTL, survives MaxAttempts wrong guesses and
// is spent by the first correct one. Neither the address nor the code is
// stored in the clear: keys carry a SHA-256 of the address and values a
// SHA-256 of address and code. The Redis store is shared by every replica;
// the memory store serves tests and single-process runs.
//
// Sending is bounded twice: one address may be sent a code once per
// Cooldown, and the whole deployment sends at most MaxSendsPerWindow codes
// per Window. The deployment-wide bound is the backstop against using the
// form to mail strangers; the Console's human check sits in front of it.
//
// signupcode 包签发并校验一次性验证码，用来证明注册人确实持有所填写的邮箱。
//
// 验证码为 6 位数字，有效期为 TTL，最多容忍 MaxAttempts 次错误，第一次答对即作废。邮箱与
// 验证码都不以明文存储：键里是邮箱的 SHA-256，值里是邮箱加验证码的 SHA-256。Redis 实现由
// 所有副本共享；内存实现用于测试与单进程运行。
//
// 发送受两道限制：同一邮箱每个 Cooldown 只能发一次；整个部署每个 Window 至多发送
// MaxSendsPerWindow 封。全部署上限是防止借表单给陌生人发信的兜底，Console 的人机验证挡在
// 它前面。
package signupcode

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// These bounds are not configurable; change them here.
//
// 这些上限不可配置，要调整就改这里。
const (
	// CodeLength is how many digits a code has.
	// CodeLength 是验证码的位数。
	CodeLength = 6
	// TTL is how long an issued code stays valid.
	// TTL 是验证码签发后的有效期。
	TTL = 10 * time.Minute
	// Cooldown is how long one address waits between two sends.
	// Cooldown 是同一邮箱两次发送之间的最短间隔。
	Cooldown = time.Minute
	// MaxAttempts is how many wrong guesses one code survives.
	// MaxAttempts 是一个验证码最多容忍的错误次数。
	MaxAttempts = 5
	// Window is the length of one deployment-wide counting window.
	// Window 是全部署发送计数窗口的长度。
	Window = time.Hour
	// MaxSendsPerWindow is how many codes the deployment sends per Window.
	// MaxSendsPerWindow 是整个部署每个 Window 至多发送的验证码数。
	MaxSendsPerWindow = 100
)

var (
	// ErrMismatch covers a wrong, expired, spent or never-issued code alike.
	//
	// ErrMismatch 同时覆盖验证码错误、过期、已用与从未签发。
	ErrMismatch = errors.New("signupcode: the code does not match")
	// ErrCooldown means this address was sent a code less than Cooldown ago.
	//
	// ErrCooldown 表示距上次向该邮箱发送不足 Cooldown。
	ErrCooldown = errors.New("signupcode: a code was sent to this address recently")
	// ErrWindowFull means the deployment reached MaxSendsPerWindow.
	//
	// ErrWindowFull 表示整个部署已达到 MaxSendsPerWindow。
	ErrWindowFull = errors.New("signupcode: too many codes sent this hour")
)

// Store issues and checks codes.
//
// Store 签发并校验验证码。
type Store interface {
	// Issue starts a cooldown for email, counts one send against the window
	// and returns a fresh code that replaces any earlier one. It returns
	// ErrCooldown or ErrWindowFull without issuing anything.
	//
	// Issue 为 email 开始冷却、在窗口中计一次发送，并返回替换旧码的新验证码。返回
	// ErrCooldown 或 ErrWindowFull 时不签发任何东西。
	Issue(ctx context.Context, email string) (string, error)
	// Consume spends code if it is the live code for email. A wrong guess
	// uses up one attempt; the last one discards the code.
	//
	// Consume 在 code 是 email 当前有效验证码时将其作废。猜错一次消耗一次机会，最后一次
	// 用完时验证码被丢弃。
	Consume(ctx context.Context, email, code string) error
	// Discard forgets email's code and cooldown, for a send that failed
	// after Issue: the person may retry at once.
	//
	// Discard 丢弃 email 的验证码与冷却，用于 Issue 之后发送失败的情况：此人可以立即重试。
	Discard(ctx context.Context, email string) error
}

// newCode returns CodeLength uniformly random digits.
//
// newCode 返回 CodeLength 位均匀随机的数字。
func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// wellFormed reports whether code is CodeLength ASCII digits. A malformed
// guess cannot match, so it is refused without spending an attempt.
//
// wellFormed 报告 code 是否为 CodeLength 位 ASCII 数字。格式不对的猜测不可能命中，因此直接
// 拒绝而不消耗机会。
func wellFormed(code string) bool {
	if len(code) != CodeLength {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// addressKey is the stored identity of an address.
//
// addressKey 是邮箱的存储标识。
func addressKey(email string) string {
	sum := sha256.Sum256([]byte(email))
	return hex.EncodeToString(sum[:])
}

// codeDigest binds a code to its address, so one digest cannot be replayed
// for another address.
//
// codeDigest 把验证码绑定到其邮箱，使同一个摘要不能挪到另一个邮箱上使用。
func codeDigest(email, code string) string {
	sum := sha256.Sum256([]byte(email + "\x00" + code))
	return hex.EncodeToString(sum[:])
}
