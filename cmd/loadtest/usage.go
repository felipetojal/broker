package main

import (
	"context"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Usage resume CPU (100% = um núcleo) e memória de um componente no cenário.
type Usage struct {
	Name       string  `json:"name"`
	Samples    int     `json:"samples"`
	MeanCPU    float64 `json:"mean_cpu_percent"`
	MaxCPU     float64 `json:"max_cpu_percent"`
	MaxMemoryM float64 `json:"max_memory_mib"`
}

type reading struct {
	name     string
	cpu, mib float64
}

// parseMemory converte o texto do docker stats, como "12.5MiB / 7.6GiB".
func parseMemory(text string) (float64, bool) {
	used, _, _ := strings.Cut(text, "/")
	used = strings.TrimSpace(used)
	for _, unit := range []struct {
		suffix string
		mib    float64
	}{{"GiB", 1024}, {"MiB", 1}, {"KiB", 1.0 / 1024}, {"B", 1.0 / (1024 * 1024)}} {
		if number, ok := strings.CutSuffix(used, unit.suffix); ok {
			v, err := strconv.ParseFloat(number, 64)
			return v * unit.mib, err == nil
		}
	}
	return 0, false
}

func dockerReadings(ctx context.Context) []reading {
	ids, err := exec.CommandContext(ctx, "docker", "compose", "ps", "-q", "motor_p", "postgres", "rabbitmq", "nginx").Output()
	if err != nil || len(strings.Fields(string(ids))) == 0 {
		return nil
	}
	args := append([]string{"stats", "--no-stream", "--format", "{{.Name}};{{.CPUPerc}};{{.MemUsage}}"}, strings.Fields(string(ids))...)
	out, err := exec.CommandContext(ctx, "docker", args...).Output()
	if err != nil {
		return nil
	}
	var result []reading
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Split(line, ";")
		if len(fields) != 3 {
			continue
		}
		cpu, err := strconv.ParseFloat(strings.TrimSuffix(fields[1], "%"), 64)
		mib, ok := parseMemory(fields[2])
		if err == nil && ok {
			result = append(result, reading{fields[0], cpu, mib})
		}
	}
	return result
}

// processReader mede um processo pelo /proc do Linux (100 ticks por segundo).
func processReader(pid string) func(context.Context) []reading {
	var lastTicks float64
	var lastTime time.Time
	return func(context.Context) []reading {
		stat, err1 := os.ReadFile("/proc/" + pid + "/stat")
		status, err2 := os.ReadFile("/proc/" + pid + "/status")
		if err1 != nil || err2 != nil {
			return nil
		}
		fields := strings.Fields(string(stat)[strings.LastIndex(string(stat), ")")+1:])
		if len(fields) < 13 {
			return nil
		}
		user, _ := strconv.ParseFloat(fields[11], 64)
		system, _ := strconv.ParseFloat(fields[12], 64)
		var mib float64
		for _, line := range strings.Split(string(status), "\n") {
			if f := strings.Fields(line); len(f) > 1 && f[0] == "VmRSS:" {
				kib, _ := strconv.ParseFloat(f[1], 64)
				mib = kib / 1024
			}
		}
		now, ticks := time.Now(), user+system
		var result []reading
		if !lastTime.IsZero() {
			result = []reading{{"motor (processo)", (ticks - lastTicks) / now.Sub(lastTime).Seconds(), mib}}
		}
		lastTicks, lastTime = ticks, now
		return result
	}
}

type sampler struct {
	cancel context.CancelFunc
	result chan []Usage
}

func startSampler(ctx context.Context, pid string) sampler {
	read := dockerReadings
	if pid != "" {
		read = processReader(pid)
	}
	ctx, cancel := context.WithCancel(ctx)
	s := sampler{cancel, make(chan []Usage, 1)}
	go func() {
		totals := map[string]*Usage{}
		for ctx.Err() == nil {
			for _, r := range read(ctx) {
				u := totals[r.name]
				if u == nil {
					u = &Usage{Name: r.name}
					totals[r.name] = u
				}
				u.Samples++
				u.MeanCPU += (r.cpu - u.MeanCPU) / float64(u.Samples)
				u.MaxCPU = max(u.MaxCPU, r.cpu)
				u.MaxMemoryM = max(u.MaxMemoryM, r.mib)
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
		var list []Usage
		for _, u := range totals {
			list = append(list, *u)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		s.result <- list
	}()
	return s
}

func (s sampler) stop() []Usage {
	s.cancel()
	return <-s.result
}
