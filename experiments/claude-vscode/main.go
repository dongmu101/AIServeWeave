// Independent plugin probe. Docker modes isolate each browser's workspace.
// Only explicit live (gateway) and native (desktop login) modes can bill.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) == 1 {
		switch args[0] {
		case "native":
			return runNative()
		case "native-hook":
			return nativeHook(os.Stdin)
		case "mock", "backend":
			handler := http.HandlerFunc(upstream)
			if args[0] == "backend" {
				handler = liveHandler(os.Stdin, os.Stdout)
			}
			srv := http.Server{Addr: "127.0.0.1:9090", Handler: handler, ReadHeaderTimeout: 5 * time.Second}
			return srv.ListenAndServe()
		case "stop":
			return stopHook(os.Stdin)
		case "result", "aborted":
			ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			if args[0] == "result" {
				return takeResult(ctx, os.Stdout)
			}
			return awaitFile(ctx, proof("aborted"))
		case "ping":
			c, err := net.DialTimeout("tcp", "127.0.0.1:3000", time.Second)
			if err != nil {
				return err
			}
			return c.Close()
		case "relay":
			conn, err := net.DialTimeout("tcp", "127.0.0.1:3000", 3*time.Second)
			if err != nil {
				return err
			}
			defer conn.Close()
			go func() { io.Copy(conn, os.Stdin); conn.Close() }()
			_, err = io.Copy(os.Stdout, conn)
			return err
		}
	}
	if len(args) < 3 || args[0] != "drive" {
		return fmt.Errorf("run via bash run.sh")
	}
	mode, ids := args[1], args[2:]
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Minute)
	defer stop()
	switch mode {
	case "pool", "serve":
		if len(ids) == 2 {
			return runPool(mode, ids)
		}
	case "single", "pair":
		if (mode == "pair" && len(ids) == 2) || (mode == "single" && len(ids) == 1) {
			return drive(ctx, ids, false)
		}
	case "live":
		if len(ids) == 1 {
			g, err := configuredGateway()
			if err != nil {
				return err
			}
			done := make(chan error, 1)
			go func() { done <- g.relay(ctx, ids[0]); stop() }()
			err = drive(ctx, ids, true)
			stop()
			if relayErr := <-done; relayErr != nil {
				return relayErr
			}
			return err
		}
	}
	return fmt.Errorf("invalid mode or container count")
}

// --network none remains in effect even while the browser is connected.
// Forward browser sockets only to the container's fixed workbench port.
func forward(ctx context.Context, l net.Listener, container string) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			cmd := exec.CommandContext(ctx, "docker", "exec", "-i", container, "/probe", "relay")
			cmd.Stdout = c
			input, err := cmd.StdinPipe()
			if err != nil {
				return
			}
			go func() { io.Copy(input, c); input.Close() }()
			cmd.Run()
		}()
	}
}

type session struct {
	ctx              context.Context
	id, lane, hookID string
	send             *json.Encoder
	receive          *json.Decoder
	close            func() error
	events           *json.Encoder
	turn             int
	pid              int
}

func open(ctx context.Context, id, lane string, mode string) (*session, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go forward(ctx, l, id)
	client, err := startBrowser(ctx, "http://"+l.Addr().String(), mode, os.Getenv("TOKEN_"+lane), "")
	if err != nil {
		l.Close()
		return nil, err
	}
	client.id, client.lane = id, lane
	closeBrowser := client.close
	client.close = func() error { defer l.Close(); return closeBrowser() }
	return client, nil
}

func startBrowser(ctx context.Context, url, mode, token, workspace string) (*session, error) {
	browser := exec.CommandContext(ctx, "node", "browser.cjs", url, mode)
	browser.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "PROBE_TOKEN=" + token}
	if mode == "native" {
		browser.Env = append(browser.Env, "AISW_WORKSPACE="+workspace,
			"AISW_CHROMIUM="+os.Getenv("AISW_CHROMIUM"), "AISW_PLAYWRIGHT_CORE="+os.Getenv("AISW_PLAYWRIGHT_CORE"))
	}
	browser.Cancel = func() error { return browser.Process.Signal(os.Interrupt) }
	browser.WaitDelay = 4 * time.Second
	browser.Stderr = os.Stderr
	in, err := browser.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := browser.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = browser.Start(); err != nil {
		return nil, err
	}
	return &session{ctx: ctx, pid: browser.Process.Pid, send: json.NewEncoder(in), receive: json.NewDecoder(out), close: func() error {
		in.Close()
		return browser.Wait()
	}}, nil
}

// Snapshot text replaces the prior display. Final text is the unrendered
// hook value, including exact Markdown. Live requests only log match counts.
func (s *session) emit(kind, text string) error {
	if s.events == nil {
		return nil
	}
	return s.events.Encode(map[string]any{"session": s.lane, "turn": s.turn, "event": kind, "text": text})
}

func (s *session) command(op, text string) error {
	if op == "send" {
		s.turn++
	}
	return s.send.Encode(map[string]string{"op": op, "text": text})
}

func (s *session) read(want string) error {
	var got string
	if err := s.receive.Decode(&got); err != nil {
		return fmt.Errorf("%s read browser: %w", s.lane, err)
	}
	if got != want {
		return fmt.Errorf("%s UI mismatch: got %d bytes, expected %d", s.lane, len(got), len(want))
	}
	log.Printf("%s UI matched %d bytes", s.lane, len(got))
	return nil
}

func (s *session) snapshot() (string, error) {
	if err := s.command("next", ""); err != nil {
		return "", err
	}
	var text string
	if err := s.receive.Decode(&text); err != nil {
		return "", err
	}
	return text, s.emit("snapshot", text)
}

func (s *session) next(want string) error {
	for {
		text, err := s.snapshot()
		if err != nil {
			return err
		}
		if text == want {
			log.Printf("%s UI matched %d bytes", s.lane, len(text))
			return nil
		}
		if text == "" || !strings.HasPrefix(want, text) {
			return fmt.Errorf("%s UI mismatch: got %d bytes, expected %d", s.lane, len(text), len(want))
		}
	}
}
func (s *session) exec(args ...string) ([]byte, error) {
	return exec.CommandContext(s.ctx, "docker", append([]string{"exec", s.id}, args...)...).Output()
}
func (s *session) final(want string) error {
	data, err := s.exec("/probe", "result")
	if err != nil {
		return fmt.Errorf("%s missing Stop hook: %w", s.lane, err)
	}
	var event hookResult
	if json.Unmarshal(data, &event) != nil || event.Session == "" || (s.hookID != "" && event.Session != s.hookID) {
		return fmt.Errorf("%s invalid or changed session", s.lane)
	}
	s.hookID = event.Session
	if event.Last != want {
		return fmt.Errorf("%s Stop mismatch: got %d bytes, expected %d", s.lane, len(event.Last), len(want))
	}
	log.Printf("%s Stop source matched %d bytes", s.lane, len(event.Last))
	return s.emit("final", event.Last)
}

// Dispatch to all workspaces before reading any reply. The mock holds both
// HTTP streams open until the controller observes the expected partial text.
func drive(ctx context.Context, ids []string, live bool) (err error) {
	var clients []*session
	for i, id := range ids {
		c, e := open(ctx, id, string(rune('A'+i)), "")
		if e != nil {
			return e
		}
		defer func() {
			if e := c.close(); err == nil {
				err = e
			}
		}()
		if !live {
			c.events = json.NewEncoder(os.Stdout)
		}
		clients = append(clients, c)
	}
	for _, c := range clients {
		if err := c.read("ready"); err != nil {
			return err
		}
	}
	if live {
		c := clients[0]
		if err := c.command("send", livePrompt); err != nil {
			return err
		}
		if err := c.next(liveAnswer); err != nil {
			return err
		}
		return c.final(liveAnswer)
	}
	return offline(clients)
}

func offline(clients []*session) error {
	for _, prompt := range []string{first, follow, cancel} {
		for _, c := range clients {
			if err := c.command("send", prompt); err != nil {
				return err
			}
		}
		// Do not release either stream until both UIs have rendered the partial reply.
		for _, c := range clients {
			r := responses(c.lane)
			partial := r.start
			switch prompt {
			case follow:
				title, _, _ := strings.Cut(r.markdown, "\n")
				partial = strings.TrimPrefix(title, "## ")
			case cancel:
				partial = r.waiting
			}
			if err := c.next(partial); err != nil {
				return err
			}
		}
		for _, c := range clients {
			r := responses(c.lane)
			switch prompt {
			case first:
				verify := `ps -eo args | grep -q "[t]ype=extensionHost" &&
                    ps -eo args | grep -q "[n]ative-binary/claude" &&
                    touch /tmp/aisw-proof/release`
				if _, err := c.exec("sh", "-c", verify); err != nil {
					return fmt.Errorf("verify and release: %w", err)
				}
				if err := c.next(r.start + r.end); err != nil {
					return err
				}
				if err := c.final(r.start + r.end); err != nil {
					return err
				}
			case follow:
				if _, err := c.exec("touch", "/tmp/aisw-proof/body"); err != nil {
					return err
				}
				rendered, err := c.snapshot()
				if err != nil {
					return err
				}
				if !strings.Contains(rendered, "示例 "+c.lane+"-"+os.Getenv("PROBE_ID")) || !strings.Contains(rendered, "你好") {
					return fmt.Errorf("%s missing rendered markdown", c.lane)
				}
				if err := c.final(r.markdown); err != nil {
					return err
				}
			}
		}
		if len(clients) == 2 && clients[0].hookID == clients[1].hookID {
			return fmt.Errorf("session ID collision")
		}
	}
	return cancelOne(clients)
}

func cancelOne(clients []*session) error {
	a := clients[0]
	if err := a.command("stop", ""); err != nil {
		return err
	}
	if err := a.read("stopped"); err != nil {
		return err
	}
	if _, err := a.exec("/probe", "aborted"); err != nil {
		return fmt.Errorf("A did not abort: %w", err)
	}
	if err := a.emit("cancelled", ""); err != nil {
		return err
	}
	log.Print("A upstream disconnected")
	if len(clients) == 2 {
		b := clients[1]
		if _, err := b.exec("touch", "/tmp/aisw-proof/finish"); err != nil {
			return err
		}
		r := responses(b.lane)
		if err := b.next(r.waiting + r.done); err != nil {
			return err
		}
		if err := b.final(r.waiting + r.done); err != nil {
			return err
		}
		log.Print("B completed after A cancellation")
	}
	return nil
}
