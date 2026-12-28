package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// A slot is exclusively owned by either the ready queue, a request or the
// recovery goroutine. Failures never cause a submitted prompt to be retried.
type slot struct {
	*session
	stop context.CancelFunc
	// The load test holds both workers after the first fragment.
	hold <-chan struct{}
}
type pool struct {
	ctx     context.Context
	key     string
	ready   chan *slot
	repairs sync.WaitGroup
	healthy atomic.Int32
}

func startSlot(ctx context.Context, id, lane string) (*slot, error) {
	lifetime, stop := context.WithCancel(ctx)
	timer := time.AfterFunc(75*time.Second, stop)
	defer timer.Stop()
	s, err := open(lifetime, id, lane, "pool")
	if err != nil {
		stop()
		return nil, err
	}
	if err = s.read("ready"); err != nil {
		stop()
		s.close()
		return nil, err
	}
	return &slot{session: s, stop: stop}, nil
}

func (s *slot) execute(ctx context.Context, input string, partial func(string) error) (string, error) {
	deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	detach := context.AfterFunc(deadline, s.stop)
	defer detach()
	if s.turn > 0 {
		if err := s.command("new", ""); err != nil {
			return "", err
		}
		if err := s.read("new"); err != nil {
			return "", err
		}
	}
	payload, _ := json.Marshal(input)
	if err := s.command("send", probePrefix+string(payload)); err != nil {
		return "", err
	}
	prefix, err := s.snapshot()
	if err != nil {
		return "", err
	}
	if prefix != "Echo" {
		return "", errors.New("unexpected first fragment")
	}
	if err = partial(prefix); err != nil {
		return "", err
	}
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-deadline.Done():
			return "", deadline.Err()
		}
	}
	if _, err = s.exec("touch", "/tmp/aisw-proof/continue"); err != nil {
		return "", err
	}
	data, err := s.exec("/probe", "result")
	if err != nil {
		return "", err
	}
	var h hookResult
	if json.Unmarshal(data, &h) != nil || h.Session == "" || h.Session == s.hookID {
		return "", errors.New("stale or invalid hook session")
	}
	encoded, ok := strings.CutPrefix(h.Last, prefix+": ")
	var returned string
	if !ok || json.Unmarshal([]byte(encoded), &returned) != nil || returned != input {
		return "", errors.New("mismatched echo payload")
	}
	s.hookID = h.Session
	return prefix + ": " + returned, deadline.Err()
}

func (p *pool) retire(s *slot) {
	p.healthy.Add(-1)
	p.repairs.Go(func() {
		s.stop()
		_ = s.close()
		start := time.Now()
		for p.ctx.Err() == nil {
			if err := restart(p.ctx, s.id); err == nil {
				fresh, err := startSlot(p.ctx, s.id, s.lane)
				if err == nil {
					log.Printf("worker %s recovered in %s", s.lane, time.Since(start).Round(time.Millisecond))
					p.healthy.Add(1)
					p.ready <- fresh
					return
				}
			}
			log.Printf("worker %s restart failed", s.lane)
			select {
			case <-p.ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	})
}

func restart(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "restart", "-t", "1", id).Run(); err != nil {
		return err
	}
	for ctx.Err() == nil {
		if exec.CommandContext(ctx, "docker", "exec", id, "/probe", "ping").Run() == nil {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return ctx.Err()
}

func runPool(mode string, ids []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if mode == "pool" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
	}
	address := "127.0.0.1:0"
	p := &pool{ctx: ctx, key: rand.Text(), ready: make(chan *slot, len(ids))}
	if mode == "serve" {
		address = "127.0.0.1:18081"
		p.key = os.Getenv("AISW_PROBE_KEY")
		if len(p.key) < 16 || strings.IndexFunc(p.key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			return errors.New("AISW_PROBE_KEY must contain at least 16 visible ASCII characters")
		}
	}
	defer func() {
		stop()
		p.repairs.Wait()
		for len(p.ready) > 0 {
			s := <-p.ready
			s.stop()
			_ = s.close()
		}
	}()
	started := time.Now()
	errs := make(chan error, len(ids))
	for i, id := range ids {
		go func() {
			s, e := startSlot(ctx, id, string(rune('A'+i)))
			if e == nil {
				p.healthy.Add(1)
				p.ready <- s
			}
			errs <- e
		}()
	}
	var startup error
	for range ids {
		startup = errors.Join(startup, <-errs)
	}
	if startup != nil {
		return startup
	}
	l, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer l.Close()
	log.Printf("ready: %d workspaces, browser startup %s, http://%s/v1/messages", len(ids), time.Since(started).Round(time.Millisecond), l.Addr())
	server := &http.Server{Handler: p, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 30 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	if mode == "pool" {
		err = benchmark(p, "http://"+l.Addr().String()+"/v1/messages")
	} else {
		select {
		case <-ctx.Done():
		case err = <-done:
		}
	}
	shutdown, finish := context.WithTimeout(context.Background(), 10*time.Second)
	defer finish()
	stop()
	if e := server.Shutdown(shutdown); e != nil {
		return fmt.Errorf("shutdown: %w", e)
	}
	return err
}
