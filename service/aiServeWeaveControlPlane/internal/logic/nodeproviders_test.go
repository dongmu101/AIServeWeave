package logic_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/remoteproviderrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/memstore"
)

// offlineProviderRouter reports every node as not connected, so writes are
// saved and left for the reconciler without sealing anything.
type offlineProviderRouter struct{}

func (offlineProviderRouter) Push(context.Context, string, uint64, []byte) (remoteproviderrouter.Result, error) {
	return remoteproviderrouter.Result{}, nil
}

func (offlineProviderRouter) Status(context.Context, string) (remoteproviderrouter.Result, error) {
	return remoteproviderrouter.Result{}, nil
}

func newNodeProviderService(t *testing.T) *logic.Service {
	t.Helper()
	secrets, err := logic.ParseProviderSecrets(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	return logic.New(memstore.New(), newFakeClock(), logic.WithNodeProviders(logic.NodeProviderConfig{Router: offlineProviderRouter{}, Secrets: secrets}))
}

func TestPutNodeProviderAcceptsLocalKindsWithoutKey(t *testing.T) {
	svc := newNodeProviderService(t)
	ctx, actor := context.Background(), platformActor()

	cli, err := svc.PutNodeProvider(ctx, actor, "gpu-1", "remote-claude", logic.NodeProviderInput{Kind: "claude", AccountDir: "~/.claude-b"})
	if err != nil {
		t.Fatalf("PutNodeProvider(claude): %v", err)
	}
	if cli.Provider.HasKey || cli.Provider.AccountDir != "~/.claude-b" || cli.Delivered {
		t.Errorf("claude view = %+v, delivered %v", cli.Provider, cli.Delivered)
	}

	token := "local-token-123456"
	server, err := svc.PutNodeProvider(ctx, actor, "gpu-1", "remote-vllm", logic.NodeProviderInput{Kind: "vllm", BaseURL: "http://127.0.0.1:8000/v1", APIKey: &token})
	if err != nil {
		t.Fatalf("PutNodeProvider(vllm): %v", err)
	}
	if !server.Provider.HasKey || server.Provider.KeyLast4 != "3456" {
		t.Errorf("vllm view = %+v", server.Provider)
	}

	// Omitting the key with the same kind and endpoint keeps it.
	kept, err := svc.PutNodeProvider(ctx, actor, "gpu-1", "remote-vllm", logic.NodeProviderInput{Kind: "vllm", BaseURL: "http://127.0.0.1:8000/v1"})
	if err != nil || !kept.Provider.HasKey {
		t.Fatalf("keeping the key: %+v, %v", kept.Provider, err)
	}
	// A new endpoint never inherits the key; a local server may then go without one.
	moved, err := svc.PutNodeProvider(ctx, actor, "gpu-1", "remote-vllm", logic.NodeProviderInput{Kind: "vllm", BaseURL: "http://10.0.0.5:8000/v1"})
	if err != nil || moved.Provider.HasKey {
		t.Fatalf("moving the endpoint: %+v, %v", moved.Provider, err)
	}

	list, err := svc.ListNodeProviders(ctx, actor, "gpu-1")
	if err != nil || len(list.Providers) != 2 {
		t.Fatalf("ListNodeProviders = %+v, %v", list, err)
	}
}

func TestPutNodeProviderStillRequiresHostedKeyAndValidInput(t *testing.T) {
	svc := newNodeProviderService(t)
	ctx, actor := context.Background(), platformActor()
	key := "sk-123"
	for name, in := range map[string]logic.NodeProviderInput{
		"hosted without key":     {Kind: "openai"},
		"cli with key":           {Kind: "claude", APIKey: &key},
		"server without url":     {Kind: "ollama"},
		"server on link-local":   {Kind: "ollama", BaseURL: "http://169.254.169.254"},
		"account dir wrong kind": {Kind: "grok", AccountDir: "/srv/a"},
		"relative account dir":   {Kind: "codex", AccountDir: "codex-b"},
	} {
		if _, err := svc.PutNodeProvider(ctx, actor, "gpu-1", "remote-x", in); !errors.Is(err, logic.ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
}
