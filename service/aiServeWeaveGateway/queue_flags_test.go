package main

import (
	"flag"
	"log/slog"
	"testing"
	"time"
)

func TestChatQueueMaxWaitDefaultAndOverrides(t *testing.T) {
	for _, tc := range []struct {
		name      string
		redisAddr string
		argument  string
		want      time.Duration
		wantError bool
	}{
		{name: "Redis enables the default", redisAddr: "redis:6379", want: 180 * time.Second},
		{name: "standalone keeps queue disabled"},
		{name: "explicit opt out", redisAddr: "redis:6379", argument: "0"},
		{name: "explicit wait", redisAddr: "redis:6379", argument: "3s", want: 3 * time.Second},
		{name: "explicit opt in requires Redis", argument: "20s", want: 20 * time.Second, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := flag.NewFlagSet(t.Name(), flag.ContinueOnError)
			wait := flags.Duration(chatQueueMaxWaitFlag, defaultChatQueueMaxWait, "")
			if tc.argument != "" {
				if err := flags.Parse([]string{"-" + chatQueueMaxWaitFlag + "=" + tc.argument}); err != nil {
					t.Fatal(err)
				}
			}
			got := effectiveChatQueueMaxWait(flags, tc.redisAddr, *wait)
			if got != tc.want {
				t.Errorf("chat queue wait = %s, want %s", got, tc.want)
			}
			if err := validateQueueFlags(0, got, tc.redisAddr); (err != nil) != tc.wantError {
				t.Errorf("validate queue flags = %v, want error %t", err, tc.wantError)
			}
		})
	}
}

func TestValidateQueueFlagsRequiresRedis(t *testing.T) {
	if err := validateQueueFlags(time.Minute, 0, ""); err == nil {
		t.Error("a workflow queue without -redis-addr was accepted")
	}
	if err := validateQueueFlags(0, time.Second, ""); err == nil {
		t.Error("a chat queue without -redis-addr was accepted")
	}
	if err := validateQueueFlags(0, 0, ""); err != nil {
		t.Errorf("both queues off without Redis must start: %v", err)
	}
	if err := validateQueueFlags(time.Minute, time.Second, "127.0.0.1:6379"); err != nil {
		t.Errorf("queues with Redis rejected: %v", err)
	}
}

func TestQueuesOffBuildNothing(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	chat, err := buildChatQueue(nil, "r1", "aisw-chat", 0, 0, 0, 0, nil, logger)
	if err != nil || chat != nil {
		t.Fatalf("chat queue with zero max wait = %v %v, want none", chat, err)
	}
	wf, closeFn, err := buildWorkflowQueue("", nil, "r1", "aisw-workflow", 0, 0, 0, 0, nil, logger)
	if err != nil || wf != nil {
		t.Fatalf("workflow queue with zero max wait = %v %v, want none", wf, err)
	}
	closeFn()
}
