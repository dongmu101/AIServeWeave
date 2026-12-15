package moderation

import (
	"crypto/rand"
	"os"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"github.com/redis/go-redis/v9"
)

func TestRedisSharedWindow(t *testing.T) {
	addr := os.Getenv("AISW_REDIS_ADDR")
	if addr == "" {
		t.Skip("set AISW_REDIS_ADDR to run the Redis contract")
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	defer client.Close()
	first, err := Load("", client, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Load("", client, nil)
	if err != nil {
		t.Fatal(err)
	}
	tenant, key := rand.Text(), rand.Text()
	messages := []runtime.ChatMessage{user("you are worthless")}
	for i, replica := range []*Engine{first, second, first} {
		d := replica.Check(t.Context(), tenant, key, messages)
		if d.LocalFallback || d.Denied != (i == 2) {
			t.Fatalf("request %d decision %+v", i, d)
		}
	}
	name := redisKey(counterKey(tenant, key, "abuse"))
	ttl, err := client.PTTL(t.Context(), name).Result()
	if err != nil || ttl <= 0 || ttl > 10*time.Minute {
		t.Fatalf("ttl=%v err=%v", ttl, err)
	}
	if err := client.Del(t.Context(), name).Err(); err != nil {
		t.Fatal(err)
	}
	if d := first.Check(t.Context(), tenant, key, messages); d.Denied || d.LocalFallback {
		t.Fatalf("expired window still denied: %+v", d)
	}
	if err := client.Del(t.Context(), name).Err(); err != nil {
		t.Fatal(err)
	}
}
