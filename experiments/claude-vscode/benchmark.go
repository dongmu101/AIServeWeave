package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type client struct {
	p   *pool
	url string
}

func (c client) call(prompt string, stream, loop bool) (*http.Response, error) {
	payload, _ := json.Marshal(object{"model": probeModel, "messages": []object{{"role": "user", "content": prompt}}, "stream": stream, "max_tokens": 128})
	req, err := http.NewRequestWithContext(c.p.ctx, "POST", c.url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.p.key)
	req.Header.Set("anthropic-version", "2023-06-01")
	if loop {
		req.Header.Set(hopHeader, "1")
	}
	return (&http.Client{Timeout: 40 * time.Second}).Do(req)
}
func (c client) verify(prompt string, stream bool) error {
	start := time.Now()
	r, err := c.call(prompt, stream, false)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("unexpected status %d", r.StatusCode)
	}
	var text string
	if !stream {
		var doc struct{ Content []struct{ Text string } }
		if json.NewDecoder(r.Body).Decode(&doc) != nil || len(doc.Content) != 1 {
			return fmt.Errorf("bad JSON message")
		}
		text = doc.Content[0].Text
	} else {
		s := bufio.NewScanner(r.Body)
		var events []string
		for s.Scan() {
			data, ok := strings.CutPrefix(s.Text(), "data: ")
			if !ok {
				continue
			}
			var event struct {
				Type  string
				Delta struct{ Text string }
			}
			if e := json.Unmarshal([]byte(data), &event); e != nil {
				return e
			}
			events = append(events, event.Type)
			text += event.Delta.Text
		}
		if s.Err() != nil {
			return s.Err()
		}
		if strings.Join(events, ",") != "message_start,content_block_start,content_block_delta,content_block_delta,content_block_stop,message_delta,message_stop" {
			return fmt.Errorf("bad SSE sequence %v", events)
		}
	}
	if text != "Echo: "+prompt {
		return fmt.Errorf("unexpected response for %s", r.Header.Get("X-Probe-Worker"))
	}
	log.Printf("worker %s stream=%v latency=%s", r.Header.Get("X-Probe-Worker"), stream, time.Since(start).Round(time.Millisecond))
	return nil
}
func (c client) status(want int, loop bool) error {
	r, err := c.call("check", false, loop)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	io.Copy(io.Discard, r.Body)
	if r.StatusCode != want {
		return fmt.Errorf("expected HTTP %d, got %d", want, r.StatusCode)
	}
	return nil
}

func benchmark(p *pool, url string) error {
	start, _ := strconv.ParseInt(os.Getenv("PROBE_START"), 10, 64)
	log.Printf("cold start (incl containers): ~%ds", time.Now().Unix()-start)
	c := client{p, url}
	if err := c.status(508, true); err != nil {
		return err
	}
	slots := []*slot{<-p.ready, <-p.ready}
	for _, w := range slots {
		p.ready <- w
	}
	if _, err := measure(slots, "ready"); err != nil {
		return err
	}
	for i := range 2 {
		if err := c.verify(fmt.Sprintf("first-%d", i), i == 0); err != nil {
			return err
		}
	}
	if err := c.saturation(); err != nil {
		return err
	}
	before, err := measure(slots, "warm")
	if err != nil {
		return err
	}
	var times []time.Duration
	type result struct {
		elapsed time.Duration
		err     error
	}
	startedLoad := time.Now()
	for round := range 30 {
		results := make(chan result, 2)
		for i := range 2 {
			go func() {
				started := time.Now()
				e := c.verify(fmt.Sprintf("并行 🧵 %d-%d", round, i), i == 0)
				results <- result{time.Since(started), e}
			}()
		}
		for range 2 {
			r := <-results
			if r.err != nil {
				return r.err
			}
			times = append(times, r.elapsed)
		}
	}
	duration := time.Since(startedLoad)
	after, err := measure(slots, "loaded")
	if err != nil {
		return err
	}
	elapsed := after.at.Sub(before.at).Seconds()
	slices.Sort(times)
	n := len(times)
	log.Printf("warm n=%d median=%s p95=%s max=%s rate=%.2f/s container cores=%.2f browser cores=%.2f",
		n, (times[n/2-1]+times[n/2])/2, times[(95*n+99)/100-1], times[n-1], float64(n)/duration.Seconds(),
		float64(after.cpuUS-before.cpuUS)/1e6/elapsed, (after.browserSeconds-before.browserSeconds)/elapsed)
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case <-time.After(30 * time.Second):
	}
	idle, err := measure(slots, "idle-30s")
	if err != nil {
		return err
	}
	return c.disconnect(idle.descendants)
}

// Hold two real, already streaming responses before sending request three.
func (c client) saturation() error {
	ready := c.p.ready
	hold := make(chan struct{})
	for range 2 {
		w := <-ready
		w.hold = hold
		ready <- w
	}
	var streams []*http.Response
	for range 2 {
		r, err := c.call("overload", true, false)
		if err != nil {
			close(hold)
			return err
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			close(hold)
			return fmt.Errorf("saturation status %d", r.StatusCode)
		}
		streams = append(streams, r)
	}
	err := c.status(429, false)
	close(hold)
	if err != nil {
		return err
	}
	for _, r := range streams {
		data, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Contains(data, []byte("event: message_stop")) {
			return fmt.Errorf("interrupted under load")
		}
	}
	log.Print("two active streams, overflow rejected with HTTP 429")
	return nil
}

func (c client) disconnect(children map[int][]int) error {
	p := c.p
	a, b := <-p.ready, <-p.ready
	p.ready <- a
	p.ready <- b
	if err := a.command("drop", ""); err != nil {
		return err
	}
	if err := c.status(503, false); err != nil {
		return err
	}
	if err := c.verify("other worker", false); err != nil {
		return err
	}
	p.repairs.Wait()
	if len(p.ready) != 2 {
		return fmt.Errorf("pool not restored")
	}
	// Exercise both after replacement so the healthy worker alone cannot pass.
	for i := range 2 {
		if err := c.verify(fmt.Sprintf("recovered-%d", i), true); err != nil {
			return err
		}
	}
	if len(children[a.pid]) < 2 {
		return errors.New("incomplete browser process sample")
	}
	for _, pid := range children[a.pid] {
		if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return fmt.Errorf("old browser process %d still present", pid)
		}
	}
	log.Printf("worker %s disconnected, %d old processes reaped, capacity restored", a.lane, len(children[a.pid]))
	return nil
}
