// bench 是一个零依赖的 HTTP 压测客户端，用于在同一台机器上公平对比 Go 与 Rust 实现。
//
// 用法：
//
//	go run ./tools/bench -url http://127.0.0.1:8787/api/hello/world -c 100 -d 10s -warmup 2s
//
// 特性：固定并发连接数、keep-alive 复用、丢弃响应体、分别记录成功/失败、输出吞吐与
// 平均/P50/P90/P95/P99/最大延迟（纳秒精度，展示为毫秒）。
package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type result struct {
	latencies []time.Duration
	errors    int64
	non2xx    int64
}

func main() {
	url := flag.String("url", "http://127.0.0.1:8787/api/ping", "目标 URL")
	concurrency := flag.Int("c", 100, "并发 worker 数（每个 worker 一条 keep-alive 连接）")
	duration := flag.Duration("d", 10*time.Second, "压测持续时间")
	warmup := flag.Duration("warmup", 2*time.Second, "预热时间")
	method := flag.String("method", "GET", "HTTP 方法")
	timeout := flag.Duration("timeout", 10*time.Second, "单请求超时")
	flag.Parse()

	transport := &http.Transport{
		MaxIdleConns:        *concurrency * 2,
		MaxIdleConnsPerHost: *concurrency * 2,
		MaxConnsPerHost:     0,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
		ForceAttemptHTTP2:   false,
	}
	client := &http.Client{Transport: transport, Timeout: *timeout}
	defer transport.CloseIdleConnections()

	// 预热（不计入结果）
	if *warmup > 0 {
		run(*url, *method, *concurrency, *warmup, client, 0)
	}

	var totalLat []time.Duration
	var totalErr, totalNon2xx int64
	start := time.Now()
	_ = start
	res := run(*url, *method, *concurrency, *duration, client, *concurrency)
	elapsed := res.elapsed
	totalLat = res.latencies
	totalErr = res.errors
	totalNon2xx = res.non2xx

	sort.Slice(totalLat, func(i, j int) bool { return totalLat[i] < totalLat[j] })
	n := len(totalLat)
	if n == 0 {
		fmt.Fprintf(os.Stderr, "没有成功的请求（errors=%d non2xx=%d）\n", totalErr, totalNon2xx)
		os.Exit(1)
	}
	var sum time.Duration
	for _, d := range totalLat {
		sum += d
	}
	avg := sum / time.Duration(n)
	pct := func(p float64) time.Duration {
		idx := int(float64(n-1) * p)
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		return totalLat[idx]
	}
	rps := float64(len(totalLat)) / elapsed.Seconds()
	fmt.Printf("url=%s method=%s c=%d d=%s elapsed=%s\n", *url, *method, *concurrency, duration.Round(time.Millisecond), elapsed.Round(time.Millisecond))
	fmt.Printf("requests=%d ok=%d non2xx=%d errors=%d rps=%.0f\n", res.sent, len(totalLat), totalNon2xx, totalErr, rps)
	fmt.Printf("latency_ms avg=%.3f p50=%.3f p90=%.3f p95=%.3f p99=%.3f max=%.3f\n",
		ms(avg), ms(pct(0.50)), ms(pct(0.90)), ms(pct(0.95)), ms(pct(0.99)), ms(totalLat[n-1]))
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

type runResult struct {
	latencies []time.Duration
	errors    int64
	non2xx    int64
	sent      int64
	elapsed   time.Duration
}

func run(url, method string, concurrency int, duration time.Duration, client *http.Client, keepConns int) runResult {
	start := time.Now()
	deadline := start.Add(duration)
	var counters struct {
		errors int64
		non2xx int64
		sent   int64
	}
	perWorker := make([][]time.Duration, concurrency)
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			lat := make([]time.Duration, 0, 1024)
			for time.Now().Before(deadline) {
				req, err := http.NewRequest(method, url, nil)
				if err != nil {
					atomic.AddInt64(&counters.errors, 1)
					continue
				}
				t0 := time.Now()
				resp, err := client.Do(req)
				if err != nil {
					atomic.AddInt64(&counters.errors, 1)
					continue
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				d := time.Since(t0)
				atomic.AddInt64(&counters.sent, 1)
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					atomic.AddInt64(&counters.non2xx, 1)
					continue
				}
				lat = append(lat, d)
			}
			perWorker[idx] = lat
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start)
	if keepConns == 0 {
		return runResult{errors: atomic.LoadInt64(&counters.errors), non2xx: atomic.LoadInt64(&counters.non2xx), sent: atomic.LoadInt64(&counters.sent), elapsed: elapsed}
	}
	total := 0
	for _, l := range perWorker {
		total += len(l)
	}
	all := make([]time.Duration, 0, total)
	for _, l := range perWorker {
		all = append(all, l...)
	}
	return runResult{
		latencies: all,
		errors:    atomic.LoadInt64(&counters.errors),
		non2xx:    atomic.LoadInt64(&counters.non2xx),
		sent:      atomic.LoadInt64(&counters.sent),
		elapsed:   elapsed,
	}
}
