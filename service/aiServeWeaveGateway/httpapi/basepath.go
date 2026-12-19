package httpapi

import "net/http"

// withAPIPathAliases normalizes Responses at the server root and Anthropic SDK
// paths with a duplicate /v1 before observation, authentication and quotas.
//
// withAPIPathAliases 在观测、认证和配额检查前统一根路径的 Responses 请求
// 和 Anthropic SDK 重复追加 /v1 的路径，不重定向或缓冲请求。
func withAPIPathAliases(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch path {
		case "/responses":
			path = "/v1/responses"
		case "/v1/v1/messages", "/v1/v1/models", "/v1" + anthropicCountPath:
			path = path[len("/v1"):]
		}
		if path != r.URL.Path {
			r = r.Clone(r.Context())
			r.URL.Path = path
			r.URL.RawPath = ""
		}
		next.ServeHTTP(w, r)
	})
}
