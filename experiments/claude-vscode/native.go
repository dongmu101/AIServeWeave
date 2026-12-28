package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// This is a short, bounded desktop verification, not a general-purpose
// subscription proxy. Each explicit test can reach the UI once per launch.
const nativeModel = "aisw-vscode-live"
const secondPrompt = "Compute 17 + 14. Reply only with the number followed by a space and the word plum. No tools or explanation."
const cancelPrompt = "List the integers 1 through 80, separated by single spaces. No tools or explanation."

type nativePool struct {
	client    *session
	key, root string
	mu        sync.Mutex
	used      map[string]bool
	failed    atomic.Bool
}

type nativeResult struct {
	hookResult
	Event      string `json:"hook_event_name"`
	Transcript string `json:"transcript_path"`
}

type nativeUsage struct {
	Input   int `json:"input_tokens"`
	Output  int `json:"output_tokens"`
	Read    int `json:"cache_read_input_tokens"`
	Created int `json:"cache_creation_input_tokens"`
}

// The hook executable lives directly under the newly created private root.
// Never log hook input, session IDs, credentials or the user transcript.
func nativeHook(in io.Reader) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	root := filepath.Dir(exe)
	var h nativeResult
	if err = json.NewDecoder(io.LimitReader(in, 1<<20)).Decode(&h); err != nil {
		return err
	}
	var name string
	switch h.Event {
	case "UserPromptSubmit":
		name = "submitted"
	case "Stop", "StopFailure":
		name = "result"
	default:
		return errors.New("unexpected hook")
	}
	if h.Event != "Stop" {
		h.Last = ""
		h.Transcript = ""
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	path := filepath.Join(root, "proof", name)
	if err = os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

var sessionID = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
var modelName = regexp.MustCompile(`^claude-[a-z0-9._-]+$`)

// Restrict usage evidence to this hook's fresh workspace and session.
func transcriptUsage(root string, h nativeResult, prompt string) (nativeUsage, string, error) {
	var zero nativeUsage
	home, err := os.UserHomeDir()
	if err != nil {
		return zero, "", err
	}
	slug := strings.NewReplacer("/", "-", ".", "-").Replace(filepath.Join(root, "work"))
	path := filepath.Join(home, ".claude", "projects", slug, h.Session+".jsonl")
	if !sessionID.MatchString(h.Session) || h.Transcript != path {
		return zero, "", errors.New("unexpected transcript location")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return zero, "", errors.New("missing or redirected transcript")
	}
	f, err := os.Open(path)
	if err != nil {
		return zero, "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return zero, "", errors.New("invalid session file")
	}
	return readUsage(io.LimitReader(f, 8<<20), h, prompt)
}

func readUsage(in io.Reader, h nativeResult, prompt string) (nativeUsage, string, error) {
	var zero nativeUsage
	s := bufio.NewScanner(in)
	s.Buffer(nil, 1<<20)
	var usage nativeUsage
	var model string
	var users, assistants int
	for s.Scan() {
		var line struct {
			Type      string
			SessionID string `json:"sessionId"`
			IsMeta    bool   `json:"isMeta"`
			Message   struct {
				Content json.RawMessage
				Model   string
				Usage   nativeUsage
			}
		}
		if json.Unmarshal(s.Bytes(), &line) != nil {
			return zero, "", errors.New("malformed session record")
		}
		if line.Type != "user" && line.Type != "assistant" {
			continue
		}
		if line.SessionID != h.Session {
			return zero, "", errors.New("unexpected session")
		}
		var command string
		if line.Type == "user" && users == 0 && json.Unmarshal(line.Message.Content, &command) == nil {
			// Claude records its own /clear and the accompanying local command
			// notice at the start of a fresh session. No other history is valid.
			if line.IsMeta && strings.HasPrefix(command, "<local-command-caveat>") ||
				!line.IsMeta && strings.HasPrefix(command, "<command-name>/clear</command-name>") {
				continue
			}
		}
		var blocks []struct{ Type, Text string }
		if json.Unmarshal(line.Message.Content, &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "text" {
			return zero, "", errors.New("unexpected conversation block")
		}
		if line.Type == "user" {
			if blocks[0].Text != prompt || line.IsMeta || assistants != 0 {
				return zero, "", errors.New("unexpected user input")
			}
			users++
		} else {
			if blocks[0].Text != h.Last || !modelName.MatchString(line.Message.Model) {
				return zero, "", errors.New("unverified assistant output")
			}
			assistants++
			usage, model = line.Message.Usage, line.Message.Model
		}
	}
	if s.Err() != nil || users != 1 || assistants != 1 || usage.Output <= 0 || usage.Input < 0 || usage.Read < 0 || usage.Created < 0 || usage.Input+usage.Read+usage.Created <= 0 {
		return zero, "", errors.New("missing usage or unexpected user history")
	}
	return usage, model, nil
}

func runNative() error {
	root, web, password := os.Getenv("AISW_NATIVE_ROOT"), os.Getenv("AISW_WEB_URL"), os.Getenv("AISW_WEB_PASSWORD")
	if !regexp.MustCompile(`^/private/tmp/aisw-vscode\.[a-zA-Z0-9]{8}$`).MatchString(root) || !regexp.MustCompile(`^http://127\.0\.0\.1:[0-9]+$`).MatchString(web) || len(password) < 32 {
		return errors.New("use run-native.sh in a private directory")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, 15*time.Minute)
	defer stop()
	client, err := startBrowser(ctx, web, "native", password, filepath.Join(root, "work"))
	if err != nil {
		return err
	}
	defer client.close()
	client.lane = "native"
	if err = client.read("ready"); err != nil {
		return err
	}
	startup, readyCancel := context.WithTimeout(ctx, 15*time.Second)
	defer readyCancel()
	if err := awaitFile(startup, filepath.Join(root, "proof", "restricted")); err != nil {
		return errors.New("extension did not launch the restricted process wrapper")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	p := &nativePool{client: client, key: rand.Text(), root: root, used: map[string]bool{}}
	const endpoint = "native-endpoint.json"
	out, err := os.OpenFile(endpoint, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(endpoint)
	err = json.NewEncoder(out).Encode(object{"base_url": "http://" + l.Addr().String(), "api_key": p.key, "model": nativeModel})
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	srv := &http.Server{
		Handler: p, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 100 * time.Second, IdleTimeout: 30 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			srv.Close()
		case <-done:
		}
	}()
	defer close(done)
	log.Printf("native workspace ready at %s", l.Addr())
	err = srv.Serve(l)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (p *nativePool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q, input, ok := acceptRequest(w, r, p.key, nativeModel, !p.failed.Load())
	if !ok {
		return
	}
	answers := map[string]string{livePrompt: liveAnswer, secondPrompt: "31 plum", cancelPrompt: ""}
	want, allowed := answers[input]
	if !allowed || q.MaxTokens != 128 {
		reject(w, 400, "invalid_request_error", "only the fixed native checks with max_tokens 128 are permitted")
		return
	}
	if !p.mu.TryLock() {
		reject(w, 429, "rate_limit_error", "workspace busy")
		return
	}
	defer p.mu.Unlock()
	if p.failed.Load() {
		reject(w, 503, "api_error", "workspace unavailable")
		return
	}
	if p.used[input] {
		reject(w, 409, "invalid_request_error", "check already attempted")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	p.used[input] = true
	result, usage, err := p.execute(r.Context(), input, want)
	if err != nil {
		p.failed.Store(true)
		log.Printf("native turn ended: %v", err)
		reject(w, 503, "api_error", "native verification incomplete")
		return
	}
	writeNative(w, q.Stream, result, usage)
}

func (p *nativePool) execute(ctx context.Context, input, want string) (string, nativeUsage, error) {
	var empty nativeUsage
	s := p.client
	proof := filepath.Join(p.root, "proof")
	for _, n := range []string{"submitted", "result"} {
		if err := os.Remove(filepath.Join(proof, n)); err != nil && !os.IsNotExist(err) {
			return "", empty, err
		}
	}
	if s.turn > 0 {
		if err := s.command("new", ""); err != nil {
			return "", empty, err
		}
		if err := s.read("new"); err != nil {
			return "", empty, err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", empty, err
	}
	if err := s.command("send", input); err != nil {
		return "", empty, err
	}
	deadline, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	if err := awaitFile(deadline, filepath.Join(proof, "submitted")); err != nil {
		return "", empty, p.interrupt(err)
	}
	log.Printf("native turn %d submitted", s.turn)
	if err := awaitFile(deadline, filepath.Join(proof, "result")); err != nil {
		return "", empty, p.interrupt(err)
	}
	var h, sub nativeResult
	for name, dst := range map[string]*nativeResult{"result": &h, "submitted": &sub} {
		b, err := os.ReadFile(filepath.Join(proof, name))
		if err != nil || json.Unmarshal(b, dst) != nil {
			return "", empty, errors.New("missing hook evidence")
		}
	}
	if h.Event != "Stop" || h.Session == "" || h.Session != sub.Session || h.Session == s.hookID {
		return "", empty, errors.New("failed or stale plugin turn")
	}
	if want == "" || strings.TrimSpace(h.Last) != want {
		return "", empty, errors.New("unexpected response to fixed check")
	}
	if err := s.next(want); err != nil {
		return "", empty, err
	}
	s.hookID = h.Session
	usage, model, err := transcriptUsage(p.root, h, input)
	if err != nil {
		return "", empty, err
	}
	log.Printf("native turn %d verified, model=%s input=%d output=%d cache_read=%d cache_creation=%d", s.turn, model, usage.Input, usage.Output, usage.Read, usage.Created)
	return h.Last, usage, nil
}

func (p *nativePool) interrupt(cause error) error {
	if err := p.client.command("stop", ""); err != nil {
		return err
	}
	if err := p.client.read("stopped"); err != nil {
		return err
	}
	return fmt.Errorf("UI stopped: %w", cause)
}

// The UI is a rendering, not a token stream. Emit only the final verified
// source, as one Messages text delta, with the plugin's actual usage.
func writeNative(w http.ResponseWriter, stream bool, text string, usage nativeUsage) {
	msg := object{"id": "msg_" + rand.Text(), "type": "message", "model": nativeModel, "role": "assistant", "content": []object{}, "stop_reason": nil, "stop_sequence": nil, "usage": usage}
	if !stream {
		msg["content"] = []object{{"type": "text", "text": text}}
		msg["stop_reason"] = "end_turn"
		respond(w, 200, msg)
		return
	}
	start := usage
	start.Output = 0
	msg["usage"] = start
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	if event(w, "message_start", object{"message": msg}) != nil || event(w, "content_block_start", object{"index": 0, "content_block": object{"type": "text", "text": ""}}) != nil || delta(w, text) != nil || event(w, "content_block_stop", object{"index": 0}) != nil {
		return
	}
	if event(w, "message_delta", object{"delta": object{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": usage}) == nil {
		_ = event(w, "message_stop", object{})
	}
}
