package deepseek

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const opening = `{"role":"user","content":"start"}`

func recordTool(c *Continuity, session, marker string, complete bool) {
	turn := c.Begin(Scope{Tenant: "tenant", Principal: "key", Model: "model", Session: session}, object{}, []json.RawMessage{[]byte(opening)})
	turn.Observe("content_block_start", object{"index": []byte("0"), "content_block": []byte(fmt.Sprintf(`{"type":"thinking","thinking":%q}`, marker))})
	turn.Observe("content_block_stop", nil)
	turn.Observe("content_block_start", object{"content_block": []byte(`{"type":"tool_use","id":"same","name":"Read"}`)})
	if complete {
		turn.Observe("message_stop", nil)
	}
}

func replayTool(c *Continuity, session string) string {
	doc := object{}
	c.Begin(Scope{Tenant: "tenant", Principal: "key", Model: "model", Session: session}, doc, []json.RawMessage{
		[]byte(opening),
		[]byte(`{"role":"assistant","content":[{"type":"tool_use","name":"Read","id":"same","input":{}}]}`),
		[]byte(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"same","content":"ok"}]}`),
	})
	return string(doc["messages"])
}

func TestContinuityLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := new(Continuity)
		defer c.Close()
		recordTool(c, "partial", "unfinished", false)
		recordTool(c, "large", strings.Repeat("x", 128<<10), true)
		if len(c.entries) != 0 {
			t.Fatal("cached partial or oversized turn")
		}
		for i := 0; i < 65; i++ {
			recordTool(c, fmt.Sprint(i), "marker", true)
			time.Sleep(time.Millisecond)
		}
		if len(c.entries) != 64 || replayTool(c, "0") != "" || replayTool(c, "1") == "" {
			t.Fatal("expected only oldest entry evicted")
		}
		time.Sleep(9 * time.Minute)
		recordTool(c, "64", "renewed", true)
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(c.entries) != 1 || !strings.Contains(replayTool(c, "64"), "renewed") {
			t.Fatal("expiry removed replacement or retained stale turns")
		}
		time.Sleep(9 * time.Minute)
		synctest.Wait()
		if len(c.entries) != 0 || replayTool(c, "64") != "" {
			t.Fatal("retained expired turn")
		}
	})
}

func TestContinuityConcurrentSessions(t *testing.T) {
	c := new(Continuity)
	defer c.Close()
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			session := fmt.Sprintf("session-%02d", i)
			for j := range 20 {
				marker := fmt.Sprintf("private-%02d-%02d", i, j)
				recordTool(c, session, marker, true)
				if !strings.Contains(replayTool(c, session), marker) {
					t.Errorf("wrong replay for %s round %d", session, j)
					return
				}
			}
		})
	}
	wg.Wait()
	c.Close()
	if len(c.entries) != 0 {
		t.Fatal("retained private turns after close")
	}
}
