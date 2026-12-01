package tunnel

import (
	"errors"
	"log/slog"
	"strings"

	"google.golang.org/grpc/status"

	"AIServeWeave/common/runtime"
)

// disconnectRule names the failure whose text contains any of its phrases.
//
// disconnectRule 为文本中含有任一短语的失败命名。
type disconnectRule struct {
	name    string
	phrases []string
}

// disconnectCauses and disconnectStages are matched in order, against
// lower-cased text: gRPC flattens the typed error that broke a connection into
// its status message, so the text is all that is left to classify. The Windows
// phrasings of the socket errors are included.
//
// disconnectCauses 与 disconnectStages 按顺序与小写文本匹配：gRPC 把弄断连接的带类型错误
// 压平成状态消息，可供分类的只剩文本。其中包含套接字错误在 Windows 上的说法。
var (
	disconnectCauses = []disconnectRule{
		{"too_many_pings", []string{"too_many_pings"}},
		{"keepalive_timeout", []string{"keepalive ping failed"}},
		{"refused", []string{"connection refused", "actively refused"}},
		{"reset", []string{"connection reset", "broken pipe", "forcibly closed"}},
		{"dns", []string{"no such host", "lookup ", "name resolver error"}},
		{"unreachable", []string{"network is unreachable", "no route to host", "host is down", "unreachable network", "unreachable host"}},
		{"tls", []string{"tls: ", "x509: "}},
		{"timeout", []string{"i/o timeout", "timed out", "deadline exceeded", "did not properly respond"}},
		{"eof", []string{": eof", "unexpected eof"}},
		{"goaway", []string{"goaway"}},
		{"closed", []string{"use of closed network connection"}},
		{"canceled", []string{"context canceled"}},
	}
	disconnectStages = []disconnectRule{
		{"connect", []string{"error while dialing"}},
		{"tls_handshake", []string{"authentication handshake failed"}},
		{"http2_preface", []string{"server preface"}},
		{"established", []string{"error reading from server", "closing transport", "keepalive ping failed"}},
	}
)

// disconnectAttrs describes what ended a connection, for the reconnect log
// line. RuntimeError.Cause may carry unsanitized detail and must not reach a
// log, so only names from the closed sets above are returned, never its text.
// An error without a Cause is already described by its Message and adds none.
//
// disconnectAttrs 为重连日志说明是什么结束了连接。RuntimeError.Cause 可能带有未脱敏的内容，
// 不得进入日志，因此只返回上面封闭集合中的名字，绝不返回其文本。没有 Cause 的错误由其
// Message 说明，不附加任何字段。
func disconnectAttrs(err error) []any {
	var re *runtime.RuntimeError
	if !errors.As(err, &re) || re.Cause == nil {
		return nil
	}
	text := strings.ToLower(re.Cause.Error())
	cause := matchDisconnect(disconnectCauses, text)
	if cause == "" {
		cause = "other"
		if text == "eof" {
			cause = "eof"
		}
	}
	attrs := []any{slog.String("cause", cause)}
	if stage := matchDisconnect(disconnectStages, text); stage != "" {
		attrs = append(attrs, slog.String("cause_stage", stage))
	}
	if st, ok := status.FromError(re.Cause); ok {
		attrs = append(attrs, slog.String("grpc_code", st.Code().String()))
	}
	return attrs
}

func matchDisconnect(rules []disconnectRule, text string) string {
	for _, rule := range rules {
		for _, phrase := range rule.phrases {
			if strings.Contains(text, phrase) {
				return rule.name
			}
		}
	}
	return ""
}
