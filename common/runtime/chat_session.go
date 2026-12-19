package runtime

import "context"

type chatSessionKey struct{}

// ChatScope contains a Gateway-derived digest of a verified tenant and key ID,
// optionally including an explicit conversation ID. It is never a credential.
type ChatScope struct {
	Digest       [32]byte
	Conversation bool
}

func WithChatScope(ctx context.Context, scope ChatScope) context.Context {
	return context.WithValue(ctx, chatSessionKey{}, scope)
}

func ChatScopeFrom(ctx context.Context) ChatScope {
	scope, _ := ctx.Value(chatSessionKey{}).(ChatScope)
	return scope
}
