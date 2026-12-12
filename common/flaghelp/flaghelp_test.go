package flaghelp

import (
	"bytes"
	"flag"
	"strings"
	"testing"
	"time"
)

func TestSectionsKeepDefaultsAndParsing(t *testing.T) {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	var out bytes.Buffer
	fs.SetOutput(&out)
	section := Sections(fs)
	section("Connection")
	token := fs.String("token", "", "private token")
	section("Queue")
	wait := fs.Duration("wait", 30*time.Second, "queue timeout")
	limit := fs.Int("limit", 8, "concurrency")
	section("Empty")
	section("Diagnostics")
	fs.Bool("verbose", false, "verbose logs")

	if err := fs.Parse([]string{"-token", "user-secret", "-limit=0"}); err != nil {
		t.Fatal(err)
	}
	if *wait != 30*time.Second || *limit != 0 || *token != "user-secret" || fs.NFlag() != 2 {
		t.Fatal("grouping changed flag parsing")
	}
	for range 2 {
		out.Reset()
		fs.Usage()
		help := out.String()
		if strings.Contains(help, "user-secret") || strings.Contains(help, "Empty") {
			t.Fatalf("unexpected usage output: %s", help)
		}
		last := -1
		for _, marker := range []string{"Connection", "-token string", "Queue", "-limit int", "(default 8)", "-wait duration", "(default 30s)", "Diagnostics", "-verbose"} {
			at := strings.Index(help, marker)
			if at <= last || strings.Count(help, marker) != 1 {
				t.Fatalf("missing, repeated or misplaced %q in %s", marker, help)
			}
			last = at
		}
	}
}
