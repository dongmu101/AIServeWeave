package main

import (
	"fmt"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type counters struct {
	at             time.Time
	cpuUS          int64
	browserSeconds float64
	descendants    map[int][]int
}

func measure(workers []*slot, label string) (counters, error) {
	totals := counters{at: time.Now(), descendants: map[int][]int{}}
	roots := map[int]bool{}
	for _, w := range workers {
		roots[w.pid] = true
		output, err := w.exec("sh", "-ec", `cd /sys/fs/cgroup
            cat memory.current memory.peak
            head -1 cpu.stat
            awk '$1=="anon" {a=$2} $1=="file" {f=$2} END {print a,f}' memory.stat
            ps -eo args | grep -c "[n]ative-binary/claude" || true`)
		if err != nil {
			return totals, fmt.Errorf("cgroup v2 metrics: %w", err)
		}
		var current, peak, cpu, anon, file, claude int64
		var key string
		if _, err := fmt.Sscan(string(output), &current, &peak, &key, &cpu, &anon, &file, &claude); err != nil || key != "usage_usec" {
			return totals, fmt.Errorf("unexpected cgroup v2 metrics %q", output)
		}
		log.Printf("%s worker=%s Claude processes=%d container MiB current=%d peak=%d anon=%d file=%d", label, w.lane, claude, current>>20, peak>>20, anon>>20, file>>20)
		if (label == "loaded" || label == "idle-30s") && claude != 1 {
			return totals, fmt.Errorf("worker %s has %d Claude processes after reuse", w.lane, claude)
		}
		totals.cpuUS += cpu
	}
	// Include Chromium's child processes. Summed RSS may count shared pages twice.
	output, err := exec.Command("ps", "-axo", "pid=,ppid=,rss=,time=").Output()
	if err != nil {
		return totals, err
	}
	type proc struct {
		parent, kb int
		seconds    float64
	}
	procs := map[int]proc{}
	for _, line := range strings.Split(string(output), "\n") {
		var pid int
		var p proc
		var elapsed string
		if _, err := fmt.Sscan(line, &pid, &p.parent, &p.kb, &elapsed); err != nil {
			continue
		}
		for _, part := range strings.Split(elapsed, ":") {
			v, _ := strconv.ParseFloat(part, 64)
			p.seconds = p.seconds*60 + v
		}
		procs[pid] = p
	}
	kb := 0
	for pid, p := range procs {
		for parent := pid; parent > 0; parent = procs[parent].parent {
			if roots[parent] {
				totals.descendants[parent] = append(totals.descendants[parent], pid)
				kb += p.kb
				totals.browserSeconds += p.seconds
				break
			}
		}
	}
	if kb == 0 {
		return totals, fmt.Errorf("browser processes not found")
	}
	log.Printf("%s browser trees combined RSS=%d MiB", label, kb>>10)
	return totals, nil
}
