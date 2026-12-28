package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Only the host gets a credential. A single fixed request may leave the
// offline container through docker exec's pipes. Title requests stay local.
const livePrompt = "Compute 19 + 23. Reply only with the number followed by a space and the word kiwi. No tools or explanation."
const liveAnswer = "42 kiwi"

type envelope struct {
	Header http.Header
	Body   json.RawMessage
}

func allowedHeaders(src http.Header) http.Header {
	dst := make(http.Header)
	for _, key := range []string{"User-Agent", "Anthropic-Beta", "Anthropic-Version", "X-Claude-Code-Session-Id"} {
		for _, v := range src.Values(key) {
			dst.Add(key, v)
		}
	}
	return dst
}

func liveHandler(input io.Reader, output io.Writer) http.HandlerFunc {
	var used atomic.Bool
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		var req struct{ Messages []message }
		if err != nil || json.Unmarshal(body, &req) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		if classify(req.Messages) != "live" {
			r.Body = io.NopCloser(bytes.NewReader(body))
			upstream(w, r)
			return
		}
		if !used.CompareAndSwap(false, true) {
			http.Error(w, "probe already sent", 409)
			return
		}
		if err := json.NewEncoder(output).Encode(envelope{allowedHeaders(r.Header), body}); err != nil {
			http.Error(w, "driver unavailable", 502)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		var last bool
		scanner := bufio.NewScanner(input)
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			if _, err := fmt.Fprintln(w, scanner.Text()); err != nil {
				return
			}
			if strings.TrimSpace(scanner.Text()) == "event: message_stop" {
				last = true
			}
			if len(scanner.Bytes()) == 0 {
				_ = http.NewResponseController(w).Flush()
				if last {
					return
				}
			}
		}
	}
}

type gateway struct {
	URL   string `json:"ANTHROPIC_BASE_URL"`
	Token string `json:"ANTHROPIC_AUTH_TOKEN"`
	Model string `json:"ANTHROPIC_MODEL"`
}

func configuredGateway() (gateway, error) {
	var settings struct{ Env gateway }
	home, err := os.UserHomeDir()
	if err != nil {
		return gateway{}, err
	}
	raw, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if err != nil {
		return gateway{}, err
	}
	if json.Unmarshal(raw, &settings) != nil || settings.Env.URL != "https://api.open7x.com" ||
		settings.Env.Token == "" || settings.Env.Model == "" {
		return gateway{}, errors.New("live requires a configured api.open7x.com gateway token and model")
	}
	return settings.Env, nil
}

func (g gateway) request(ctx context.Context, env envelope) (*http.Request, error) {
	var req struct {
		Messages []message
		Model    string
		Stream   bool
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(env.Body, &req) != nil || !req.Stream || req.Model != g.Model ||
		classify(req.Messages) != "live" || json.Unmarshal(env.Body, &fields) != nil {
		return nil, errors.New("unexpected live payload")
	}
	// Bound the only billable request, including any thinking tokens.
	fields["max_tokens"] = json.RawMessage("512")
	body, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, g.URL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header = allowedHeaders(env.Header)
	r.Header.Set(hopHeader, "1")
	r.Header.Set("Authorization", "Bearer "+g.Token)
	r.Header.Set("Content-Type", "application/json")
	return r, nil
}

// Verify the gateway's text independently of the UI and Stop hook.
// Never print the request, credentials, reasoning or error response body.
func (g gateway) exchange(ctx context.Context, in io.Reader, out io.Writer) error {
	var env envelope
	if err := json.NewDecoder(io.LimitReader(in, 9<<20)).Decode(&env); err != nil {
		return fmt.Errorf("receive extension request: %w", err)
	}
	req, err := g.request(ctx, env)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	log.Printf("live gateway %s model=%s status=%d", req.URL.Host, g.Model, resp.StatusCode)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return errors.New("expected a successful SSE response")
	}
	return copyStream(resp.Body, out)
}

func copyStream(in io.Reader, out io.Writer) error {
	s := bufio.NewScanner(io.LimitReader(in, 8<<20))
	s.Buffer(nil, 1<<20)
	var text strings.Builder
	stopped := false
	parts := 0
	for s.Scan() {
		line := s.Text()
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			var e struct {
				Type  string
				Delta struct{ Type, Text string }
			}
			if json.Unmarshal([]byte(data), &e) != nil || e.Type == "error" {
				return errors.New("invalid or failed SSE event")
			}
			if e.Type == "content_block_delta" && e.Delta.Type == "text_delta" {
				text.WriteString(e.Delta.Text)
				parts++
			}
			if e.Type == "message_stop" {
				stopped = true
			}
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
		if stopped && line == "" {
			break
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	if !stopped || strings.TrimSpace(text.String()) != liveAnswer {
		return errors.New("live response incomplete or unexpected")
	}
	log.Printf("live answer matched across %d text deltas", parts)
	return nil
}

func (g gateway) relay(ctx context.Context, id string) error {
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", id, "/probe", "backend")
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	err = g.exchange(ctx, output, input)
	input.Close()
	if err == nil {
		<-ctx.Done()
	}
	return err
}
