// Command loadsim predicts what the conversation order pipeline does under a
// sustained message arrival rate (for example 1000 WhatsApp messages/second).
//
// It is a deterministic queueing model. Every constant below is the real value
// used by the server right now (file references in ORDER_FLOW_READINESS_REPORT.md)
// or a clearly named latency assumption. It does not touch the database or any
// external provider, so it runs anywhere.
package main

import (
	"container/heap"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
)

type params struct {
	name string

	dbConns     int
	queryMs     float64
	inboundQ    int // DB queries per inbound webhook message (synchronous path)
	eventQ      int // DB queries per outbox event
	jobQ        int // DB queries per assistant job
	dispatcherT float64
	batch       int
	eventWorker int
	jobWorkers  int
	aiFraction  float64 // share of jobs that call the AI (rest are superseded bursts)
	aiServiceS  float64 // mean Gemini turn time (seconds)
	waServiceS  float64 // outbound WhatsApp HTTP call (seconds)
	waRate      float64 // outbound WhatsApp messages/second limit (0 = unlimited)
}

const (
	asisJobWorkers = 1 // workflows/service.go: StartBackgroundWorkers runs jobs serially
	asisRate       = 0.0
)

func asisPreset() params {
	return params{
		name:        "as-is",
		dbConns:     25,  // database/database.go: SetMaxOpenConns(25)
		queryMs:     1.5, // assumption: indexed query/commit time on local Postgres
		inboundQ:    13,  // webhook lookup + persist + customer + conversation + message + outbox + status
		eventQ:      9,   // claim + active check + workflows + enrich + summary-due + job insert/complete
		jobQ:        22,  // history, business, catalogue, order context, payment methods, reply writes
		dispatcherT: 2.0, // routes.go: StartDispatcher(2s)
		batch:       20,  // dispatcher.go: ProcessPendingEvents(ctx, 20)
		eventWorker: 4,   // config default WORKFLOW_WORKERS=4
		jobWorkers:  asisJobWorkers,
		aiFraction:  1.0,
		aiServiceS:  2.5, // assumption: one Gemini turn with 0-3 catalogue look-ups
		waServiceS:  0.3, // assumption: Meta Cloud API send round-trip
		waRate:      80,  // Meta Cloud API default per phone number
	}
}

// targetPreset is the capacity configuration the report recommends for
// 1000 messages/second.
func targetPreset() params {
	return params{
		name:        "target",
		dbConns:     100,
		queryMs:     1.0,
		inboundQ:    3,  // async ingest: validate signature, insert raw rows, ACK
		eventQ:      2,  // claim-free loop inserts the durable job directly
		jobQ:        20, // processing still reads catalogue, cart and writes the reply
		dispatcherT: 0,  // no ticker sleep; claim continuously
		batch:       500,
		eventWorker: 128,
		jobWorkers:  1200, // 1000 msg/s x 40% AI x 2.5s = 1000 concurrent turns
		aiFraction:  0.4,  // burst coalescing: 6 of 10 messages superseded before the AI call
		aiServiceS:  2.5,
		waServiceS:  0.3,
		waRate:      0, // assumes enough phone numbers / throughput tier provisioned
	}
}

type server struct {
	free float64
}

type serverHeap []*server

func (h serverHeap) Len() int           { return len(h) }
func (h serverHeap) Less(i, j int) bool { return h[i].free < h[j].free }
func (h serverHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *serverHeap) Push(x any)        { *h = append(*h, x.(*server)) }
func (h *serverHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

type result struct {
	name       string
	arrived    int
	outbox     int
	jobs       int
	done       int
	repliesA   int
	p50, p95   float64 // reply latency seconds for completed replies
	maxLat     float64
	over24h    int
	outProj    float64 // projected outbox wait for a message arriving at the end
	jobProj    float64 // projected job wait after outbox for that message
	totalProj  float64
	dbUtil     float64
	stageCap   map[string]float64
	bottleneck string
}

func simulate(p params, rate, duration float64) result {
	n := int(rate * duration)
	if n > 2_000_000 {
		n = 2_000_000
	}
	// Stage capacities (messages or events per second).
	eventDur := float64(p.eventQ)*p.queryMs/1000.0 + 0.002
	dispatcherPeriod := p.dispatcherT
	batchDur := math.Ceil(float64(p.batch)/float64(p.eventWorker)) * eventDur
	if batchDur > dispatcherPeriod {
		dispatcherPeriod = batchDur
	}
	outboxCap := 0.0
	if dispatcherPeriod > 0 {
		outboxCap = float64(p.batch) / dispatcherPeriod
	}
	avgJobDur := float64(p.jobQ)*p.queryMs/1000.0 + p.aiFraction*p.aiServiceS
	jobCap := float64(p.jobWorkers) / avgJobDur
	ingestCap := float64(p.dbConns) / (float64(p.inboundQ) * p.queryMs / 1000.0)
	dbCapQPS := float64(p.dbConns) * 1000.0 / p.queryMs
	caps := map[string]float64{
		"ingest(DB pool)": ingestCap,
		"outbox":          outboxCap,
		"assistant jobs":  jobCap,
	}
	if p.waRate > 0 {
		caps["WhatsApp send"] = p.waRate
	}
	totalCap := math.Inf(1)
	bottleneck := ""
	for k, v := range caps {
		if v < totalCap {
			totalCap = v
			bottleneck = k
		}
	}

	// Outbox: dispatcher claims pending events (never before they arrive) and
	// processes each batch with event workers.
	outDone := make([]float64, 0, n)
	processed := 0
	start := p.dispatcherT
	for processed < n && start <= duration {
		// Never claim events before they arrive.
		nextArrival := float64(processed) / rate
		if nextArrival > start {
			start = nextArrival
		}
		avail := int(math.Floor(start*rate+1e-9)) + 1 - processed
		if avail < 1 {
			avail = 1
		}
		k := p.batch
		if n-processed < k {
			k = n - processed
		}
		if avail < k {
			k = avail
		}
		for j := 0; j < k; j++ {
			round := float64(j / p.eventWorker)
			t := start + (round+1)*eventDur
			if t <= duration {
				outDone = append(outDone, t)
			} else {
				outDone = append(outDone, -1)
			}
			processed++
		}
		batchEnd := start + math.Ceil(float64(k)/float64(p.eventWorker))*eventDur
		if p.dispatcherT > 0 {
			// Ticker: the next tick is at least dispatcherT after this one,
			// or immediately after the batch when the batch overran it.
			start += p.dispatcherT
			if batchEnd > start {
				start = batchEnd
			}
		} else {
			start = batchEnd
		}
	}
	jobsInWindow := 0
	for _, t := range outDone {
		if t >= 0 {
			jobsInWindow++
		}
	}
	outboxCompleted := jobsInWindow
	outboxPending := n - outboxCompleted

	// Background jobs: FIFO queue served by jobWorkers concurrent servers.
	h := &serverHeap{}
	heap.Init(h)
	for i := 0; i < p.jobWorkers; i++ {
		heap.Push(h, &server{})
	}
	latencies := make([]float64, 0, jobsInWindow)
	waFree := 0.0
	jobDone := 0
	dbJobQuerySeconds := 0.0
	aiCounter := 0.0
	for i, arr := range outDone {
		if arr < 0 {
			continue
		}
		dbJobQuerySeconds += float64(p.jobQ) * p.queryMs / 1000.0
		aiCounter += p.aiFraction
		ai := aiCounter >= 1
		if ai {
			aiCounter -= 1
		}
		dur := float64(p.jobQ)*p.queryMs/1000.0 + 0.0001
		if ai {
			dur += p.aiServiceS
		}
		srv := heap.Pop(h).(*server)
		start := math.Max(arr, srv.free)
		finish := start + dur
		srv.free = finish
		heap.Push(h, srv)
		if ai {
			// Outbound WhatsApp send happens after the AI turn.
			if p.waRate > 0 {
				sendStart := math.Max(finish, waFree)
				waFree = sendStart + 1.0/p.waRate
				finish = sendStart + p.waServiceS
			} else {
				finish += p.waServiceS
			}
			if finish <= duration+p.waServiceS {
				latency := finish - float64(i)/rate
				latencies = append(latencies, latency)
				if latency > 24*3600 {
					// counted below
				}
			}
		}
		if srv.free <= duration {
			jobDone++
		}
	}

	sort.Float64s(latencies)
	over24 := 0
	for _, v := range latencies {
		if v > 24*3600 {
			over24++
		}
	}
	p50, p95, maxLat := 0.0, 0.0, 0.0
	if len(latencies) > 0 {
		p50 = latencies[len(latencies)*50/100]
		p95 = latencies[len(latencies)*95/100]
		maxLat = latencies[len(latencies)-1]
	}

	// Projected latency for a message that arrives at the end of the window.
	outBoxWait := 0.0
	if outboxPending > 0 && outboxCap > 0 {
		outBoxWait = float64(outboxPending) / outboxCap
	}
	jobPending := outboxCompleted - jobDone
	if jobPending < 0 {
		jobPending = 0
	}
	jobWait := 0.0
	if jobPending > 0 && jobCap > 0 {
		jobWait = float64(jobPending) / jobCap
	}
	// DB utilisation: inbound ingest + outbox events + assistant jobs.
	dbQPS := rate*float64(p.inboundQ) +
		(float64(outboxCompleted)/duration)*float64(p.eventQ) +
		(dbJobQuerySeconds/duration)*1000.0
	dbUtil := dbQPS / dbCapQPS * 100
	if dbUtil > 100 {
		dbUtil = 100
	}

	return result{
		name: p.name, arrived: n, outbox: outboxCompleted, jobs: jobsInWindow, done: jobDone,
		repliesA: len(latencies), p50: p50, p95: p95, maxLat: maxLat, over24h: over24,
		outProj: outBoxWait, jobProj: jobWait, totalProj: outBoxWait + jobWait + avgJobDur + p.waServiceS,
		dbUtil: dbUtil, stageCap: caps, bottleneck: bottleneck,
	}
}

func fmtDur(s float64) string {
	switch {
	case s < 1:
		return fmt.Sprintf("%.2fs", s)
	case s < 90:
		return fmt.Sprintf("%.1fs", s)
	case s < 5400:
		return fmt.Sprintf("%.1fmin", s/60)
	default:
		return fmt.Sprintf("%.1fh", s/3600)
	}
}

func printResult(r result, rate float64) {
	fmt.Printf("\nArrival %s msg/s over 10 min — stage capacities (msg/s):", fmtRate(rate))
	keys := make([]string, 0, len(r.stageCap))
	for k := range r.stageCap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := r.stageCap[k]
		if v < 10 {
			fmt.Printf("  %s=%.2f", k, v)
		} else {
			fmt.Printf("  %s=%.0f", k, v)
		}
	}
	fmt.Printf("  | first bottleneck: %s\n", r.bottleneck)
	fmt.Printf("  arrived=%d  outbox_processed=%d  jobs_created=%d  jobs_completed=%d  replies_completed=%d\n",
		r.arrived, r.outbox, r.jobs, r.done, r.repliesA)
	fmt.Printf("  reply latency (completed): p50=%s p95=%s max=%s\n",
		fmtDur(r.p50), fmtDur(r.p95), fmtDur(r.maxLat))
	fmt.Printf("  end-of-window backlog: outbox_wait=%s job_wait=%s projected_reply=%s\n",
		fmtDur(r.outProj), fmtDur(r.jobProj), fmtDur(r.totalProj))
	fmt.Printf("  DB pool utilisation=%.0f%%  replies delivered after 24h=%d\n", r.dbUtil, r.over24h)
}

func fmtRate(r float64) string {
	if r == math.Trunc(r) {
		return fmt.Sprintf("%.0f", r)
	}
	return fmt.Sprintf("%.1f", r)
}

func main() {
	mode := flag.String("scenario", "all", "all | asis | target")
	duration := flag.Float64("duration", 600, "simulated seconds")
	flag.Parse()

	fmt.Println("Bizup conversation order pipeline — load simulation")
	fmt.Println(strings.Repeat("=", 64))

	switch *mode {
	case "all", "asis":
		p := asisPreset()
		for _, rate := range []float64{1, 10, 50, 100, 1000} {
			printResult(simulate(p, rate, *duration), rate)
		}
	case "target":
		p := targetPreset()
		printResult(simulate(p, 1000, *duration), 1000)
	default:
		fmt.Fprintf(os.Stderr, "unknown scenario %q\n", *mode)
		os.Exit(2)
	}

	if *mode == "all" {
		fmt.Println("\n" + strings.Repeat("-", 64))
		fmt.Println("Recommended target configuration at 1000 msg/s (async ingest, continuous dispatcher, concurrent job workers, burst coalescing):")
		printResult(simulate(targetPreset(), 1000, *duration), 1000)
	}
}
