// Command loadsim models the conversation processing pipeline under sustained
// WhatsApp message arrival rates.
//
// It has two parts:
//  1. The legacy "as-is" capacity model from ORDER_FLOW_READINESS_REPORT.md
//     (one serial background-job loop, 2s dispatcher ticker, synchronous send).
//  2. A discrete-event simulation of the implemented conversation pipeline:
//     inbound persistence, per-conversation FIFO sequence, coalescing window,
//     conversation-keyed workers with leases, shared Gemini gate (concurrency
//     + RPM), independent outbound sender workers with per-number pacing,
//     bounded retries and failure recovery.
//
// Every constant is either a real default from the server configuration
// (partner file comments) or a clearly named latency/failure assumption. It
// does not touch PostgreSQL or any external provider. Simulator results are
// predictions, not measurements.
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

// ─── Simulator configuration ─────────────────────────────────────────────────

type simConfig struct {
	name string

	dbPool      int     // DB_MAX_OPEN_CONNS default 25
	queryMs     float64 // assumption: indexed query/commit cost on local Postgres
	inboundQ    int     // queries per inbound webhook persist
	turnQ       int     // queries per claimed turn (claim, history, cart, complete)
	outboundQ   int     // queries per outbound delivery attempt
	convWorkers int     // CONVERSATION_WORKERS default 8
	outWorkers  int     // OUTBOUND_WORKERS default 8
	maxConvers  int     // active conversation pool in the simulation
	coalesceS   float64 // CONVERSATION_COALESCE_WINDOW default 1.5s
	maxBatch    int     // CONVERSATION_MAX_BATCH default 20
	maxAttempts int     // CONVERSATION_MAX_ATTEMPTS default 5

	aiServiceS   float64 // assumption: one Gemini turn with look-ups
	waServiceS   float64 // assumption: Meta Cloud API send round-trip
	geminiConc   int     // GEMINI_MAX_CONCURRENT default 16
	geminiRPM    int     // assumption: provider account quota (configurable)
	waRatePerSec float64 // WHATSAPP_RATE_PER_SECOND default 80 per number
	aiFailPct    int     // assumption: deterministic transient AI failure rate
	waFailPct    int     // assumption: deterministic transient WA failure rate
	retryBackoff float64 // first retry backoff seconds (jittered in code)
}

func newPipelineConfig() simConfig {
	return simConfig{
		name:         "conversation-pipeline",
		dbPool:       25,
		queryMs:      1.0,
		inboundQ:     8,
		turnQ:        10,
		outboundQ:    4,
		convWorkers:  8,
		outWorkers:   8,
		maxConvers:   500,
		coalesceS:    1.5,
		maxBatch:     20,
		maxAttempts:  5,
		aiServiceS:   2.5,
		waServiceS:   0.3,
		geminiConc:   16,
		geminiRPM:    600,
		waRatePerSec: 80,
		aiFailPct:    1,
		waFailPct:    1,
		retryBackoff: 2.0,
	}
}

// ─── Event heap ──────────────────────────────────────────────────────────────

type simEvent struct {
	t       float64
	kind    int // 0 = turn start/retry, 1 = outbound ready/retry
	conv    int
	attempt int
}

type eventHeap []simEvent

func (h eventHeap) Len() int           { return len(h) }
func (h eventHeap) Less(i, j int) bool { return h[i].t < h[j].t }
func (h eventHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *eventHeap) Push(x any)        { *h = append(*h, x.(simEvent)) }
func (h *eventHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// minHeap of free times for workers / gate slots.
type freeHeap []float64

func (h freeHeap) Len() int           { return len(h) }
func (h freeHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h freeHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *freeHeap) Push(x any)        { *h = append(*h, x.(float64)) }
func (h *freeHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func popFree(h *freeHeap, now float64) (float64, bool) {
	if len(*h) == 0 {
		return now, false
	}
	v := heap.Pop(h).(float64)
	if v < now {
		v = now
	}
	return v, true
}

// ─── Conversation state ──────────────────────────────────────────────────────

type convState struct {
	pending     []float64 // arrival times of unfrozen pending messages
	frozen      []float64 // messages frozen into the current turn
	busyUntil   float64   // conversation serialization: running turn / retry wait
	running     bool      // a turn is currently executing
	scheduled   bool      // a turn event exists in the heap
	scheduledAt float64
	firstFrozen float64
	outFree     float64
}

type simResult struct {
	name        string
	rate        float64
	arrived     int64
	persisted   int64
	turns       int64
	aiCalls     int64
	outAttempts int64
	outSent     int64
	retries     int64
	failures    int64
	p50         float64
	p95         float64
	p99         float64
	maxLat      float64
	backlogMsgs int64
	oldestAge   float64
	aiBacklog   int
	outBacklog  int
	dbUtil      float64
	aiUtil      float64
	waUtil      float64
	bottleneck  string
	stageCaps   map[string]float64
	simDuration float64
}

func deterministicFail(index, attempt, pct int) bool {
	// attempt 0 is the first try; retries (attempt >= 1) succeed so the
	// simulation stays bounded like the max-attempts policy.
	if pct <= 0 || attempt > 0 {
		return false
	}
	h := (uint64(index+1) * 2654435761) % 100
	return int(h) < pct
}

func simulatePipeline(cfg simConfig, rate, duration float64) simResult {
	n := int(rate * duration)
	if n > 2_000_000 {
		n = 2_000_000
	}
	convStates := make([]convState, cfg.maxConvers)
	for i := range convStates {
		convStates[i].outFree = 0
	}

	turnWorkers := &freeHeap{}
	heap.Init(turnWorkers)
	for i := 0; i < cfg.convWorkers; i++ {
		heap.Push(turnWorkers, 0.0)
	}
	outWorkers := &freeHeap{}
	heap.Init(outWorkers)
	for i := 0; i < cfg.outWorkers; i++ {
		heap.Push(outWorkers, 0.0)
	}
	gateSlots := &freeHeap{}
	heap.Init(gateSlots)
	for i := 0; i < cfg.geminiConc; i++ {
		heap.Push(gateSlots, 0.0)
	}
	gateNextRPM := 0.0
	waNext := 0.0

	turnEvents := &eventHeap{}
	outEvents := &eventHeap{}
	heap.Init(turnEvents)
	heap.Init(outEvents)

	latencies := make([]float64, 0, n)
	nextArrival := func(idx int) float64 { return float64(idx) / rate }
	convFor := func(idx int) int {
		// Deterministic spread across conversations.
		return int((uint64(idx) * 2654435761) % uint64(cfg.maxConvers))
	}

	var (
		persisted   int64
		turns       int64
		aiCalls     int64
		outAttempts int64
		outSent     int64
		retries     int64
		failures    int64
		turnIdx     int
		outIdx      int
	)
	pendingLatency := make([][]float64, cfg.maxConvers)

	scheduleTurn := func(at float64, conv int) {
		st := &convStates[conv]
		if st.scheduled {
			return
		}
		if at < st.busyUntil {
			at = st.busyUntil
		}
		st.running = false
		st.scheduled = true
		st.scheduledAt = at
		heap.Push(turnEvents, simEvent{t: at, kind: 0, conv: conv})
	}

	handleArrival := func(idx int, arr float64) {
		conv := convFor(idx)
		st := &convStates[conv]
		persisted++
		if arr <= duration {
			st.pending = append(st.pending, arr)
		}
		if st.running || len(st.frozen) > 0 {
			// Messages arriving during generation (or a retry wait) belong to
			// the next turn; the current turn owns its frozen batch.
			return
		}
		if st.scheduled {
			// Coalescing window extends with newer messages unless the
			// batch is already at maxBatch.
			if len(st.pending) >= cfg.maxBatch {
				// Keep the earlier eligibility (maxBatch bypass).
			} else if arr+cfg.coalesceS > st.scheduledAt {
				st.scheduledAt = arr + cfg.coalesceS
				heap.Push(turnEvents, simEvent{t: st.scheduledAt, kind: 0, conv: conv})
			}
			return
		}
		if len(st.pending) == 0 && len(st.frozen) == 0 {
			return
		}
		at := arr + cfg.coalesceS
		if len(st.pending) >= cfg.maxBatch {
			at = arr
		}
		scheduleTurn(at, conv)
	}

	processTurnEvent := func(ev simEvent) {
		st := &convStates[ev.conv]
		if !st.scheduled {
			return
		}
		// Stale extended event: a newer event was pushed for the same turn.
		if ev.t < st.scheduledAt-1e-9 {
			return
		}
		now := ev.t
		st.running = true
		// Allocate worker and Gemini gate slot.
		workerFree, _ := popFree(turnWorkers, now)
		gateFree, _ := popFree(gateSlots, workerFree)
		start := math.Max(now, math.Max(workerFree, gateFree))
		if cfg.geminiRPM > 0 {
			if gateNextRPM > start {
				start = gateNextRPM
			}
			gateNextRPM = start + 60.0/float64(cfg.geminiRPM)
		}
		if start > duration {
			// Never starts in the window; leave queued.
			heap.Push(turnWorkers, workerFree)
			heap.Push(gateSlots, gateFree)
			st.scheduled = false
			st.running = false
			return
		}

		// Freeze every message that arrived before the claim at start time.
		if len(st.frozen) == 0 {
			keep := st.pending[:0]
			for _, arr := range st.pending {
				if arr <= start {
					st.frozen = append(st.frozen, arr)
				} else {
					keep = append(keep, arr)
				}
			}
			st.pending = keep
		}
		if len(st.frozen) == 0 {
			// Event fired with no message (all consumed); reschedule later if
			// a pending message arrives.
			heap.Push(turnWorkers, workerFree)
			heap.Push(gateSlots, gateFree)
			st.scheduled = false
			st.running = false
			return
		}

		turnIdx++
		aiCalls++
		turnDur := cfg.aiServiceS + float64(cfg.turnQ)*cfg.queryMs/1000.0
		finish := start + turnDur
		heap.Push(turnWorkers, finish)
		heap.Push(gateSlots, finish)
		st.busyUntil = finish

		if deterministicFail(turnIdx, ev.attempt, cfg.aiFailPct) && ev.attempt < cfg.maxAttempts {
			retries++
			backoff := cfg.retryBackoff * float64(int(1)<<min(ev.attempt, 4))
			next := finish + backoff
			st.busyUntil = next
			st.running = false
			st.scheduledAt = next
			heap.Push(turnEvents, simEvent{t: next, kind: 0, conv: ev.conv, attempt: ev.attempt + 1})
			return
		}

		turns++
		firstArr := st.frozen[0]
		replyReady := finish
		st.frozen = nil
		st.running = false
		if len(st.pending) > 0 {
			nextAt := replyReady + cfg.coalesceS
			if len(st.pending) >= cfg.maxBatch {
				nextAt = replyReady
			}
			st.scheduled = true
			st.scheduledAt = nextAt
			heap.Push(turnEvents, simEvent{t: nextAt, kind: 0, conv: ev.conv})
		} else {
			st.scheduled = false
		}
		heap.Push(outEvents, simEvent{t: replyReady, kind: 1, conv: ev.conv})
		_ = firstArr
		// Latency is computed when the outbound send completes; keep the
		// arrival time on a side map keyed by schedule order.
		pendingLatency[ev.conv] = append(pendingLatency[ev.conv], firstArr)
	}

	processOutEvent := func(ev simEvent) {
		st := &convStates[ev.conv]
		outIdx++
		outAttempts++
		workerFree, _ := popFree(outWorkers, ev.t)
		start := math.Max(ev.t, workerFree)
		if st.outFree > start {
			start = st.outFree
		}
		if cfg.waRatePerSec > 0 {
			if waNext > start {
				start = waNext
			}
			waNext = start + 1.0/cfg.waRatePerSec
		}
		finish := start + cfg.waServiceS + float64(cfg.outboundQ)*cfg.queryMs/1000.0
		st.outFree = finish
		if deterministicFail(outIdx, ev.attempt, cfg.waFailPct) && ev.attempt < cfg.maxAttempts {
			retries++
			backoff := cfg.retryBackoff * float64(int(1)<<min(ev.attempt, 4))
			heap.Push(outWorkers, finish)
			heap.Push(outEvents, simEvent{t: finish + backoff, kind: 1, conv: ev.conv, attempt: ev.attempt + 1})
			return
		}
		heap.Push(outWorkers, finish)
		if len(pendingLatency[ev.conv]) > 0 {
			arr := pendingLatency[ev.conv][0]
			pendingLatency[ev.conv] = pendingLatency[ev.conv][1:]
			if finish <= duration+5*math.Max(cfg.aiServiceS, 1) {
				latencies = append(latencies, finish-arr)
			}
			outSent++
		}
	}

	next := 0
	for next < n || turnEvents.Len() > 0 || outEvents.Len() > 0 {
		arrT := math.Inf(1)
		if next < n {
			arrT = nextArrival(next)
		}
		turnT := math.Inf(1)
		if turnEvents.Len() > 0 {
			turnT = (*turnEvents)[0].t
		}
		outT := math.Inf(1)
		if outEvents.Len() > 0 {
			outT = (*outEvents)[0].t
		}
		t := math.Min(arrT, math.Min(turnT, outT))
		if t == math.Inf(1) {
			break
		}
		if arrT <= turnT && arrT <= outT {
			// Process all arrivals at this time.
			for next < n && nextArrival(next) <= t+1e-12 {
				handleArrival(next, nextArrival(next))
				next++
			}
			continue
		}
		if turnT <= outT {
			ev := heap.Pop(turnEvents).(simEvent)
			if ev.t > duration+24*3600 {
				// Far future; stop simulating.
				break
			}
			processTurnEvent(ev)
		} else {
			ev := heap.Pop(outEvents).(simEvent)
			if ev.t > duration+24*3600 {
				break
			}
			processOutEvent(ev)
		}
	}

	sort.Float64s(latencies)
	percentile := func(p float64) float64 {
		if len(latencies) == 0 {
			return 0
		}
		idx := int(float64(len(latencies)) * p)
		if idx >= len(latencies) {
			idx = len(latencies) - 1
		}
		return latencies[idx]
	}
	maxLat := 0.0
	if len(latencies) > 0 {
		maxLat = latencies[len(latencies)-1]
	}

	// End-of-window backlog and oldest pending age.
	var backlogMsgs int64
	oldest := 0.0
	queuedTurns := 0
	for i := range convStates {
		st := &convStates[i]
		if len(st.pending)+len(st.frozen) > 0 {
			queuedTurns++
		}
		for _, arr := range st.pending {
			if arr <= duration {
				backlogMsgs++
				if age := duration - arr; age > oldest {
					oldest = age
				}
			}
		}
		for _, arr := range st.frozen {
			if arr <= duration {
				backlogMsgs++
				if age := duration - arr; age > oldest {
					oldest = age
				}
			}
		}
	}

	// DB utilisation: total query time across the pool.
	totalQueries := float64(persisted)*float64(cfg.inboundQ) +
		float64(turns+retries)*float64(cfg.turnQ) +
		float64(outAttempts)*float64(cfg.outboundQ)
	dbBusy := totalQueries * cfg.queryMs / 1000.0
	dbUtil := dbBusy / (duration * float64(cfg.dbPool)) * 100
	if dbUtil > 100 {
		dbUtil = 100
	}
	aiCapacity := math.Min(float64(cfg.convWorkers), float64(cfg.geminiConc))
	aiUtil := float64(aiCalls) * cfg.aiServiceS / (duration * aiCapacity) * 100
	waCap := float64(cfg.outWorkers)
	if cfg.waRatePerSec > 0 && cfg.waRatePerSec < waCap {
		waCap = cfg.waRatePerSec
	}
	waUtil := float64(outAttempts) * cfg.waServiceS / (duration * waCap) * 100
	if cfg.waRatePerSec > 0 {
		if paceUtil := float64(outAttempts) / (duration * cfg.waRatePerSec) * 100; paceUtil > waUtil {
			waUtil = paceUtil
		}
	}

	stageCaps := map[string]float64{
		"inbound DB pool": float64(cfg.dbPool) / (float64(cfg.inboundQ) * cfg.queryMs / 1000.0),
		"turn workers":    aiCapacity / (cfg.aiServiceS + float64(cfg.turnQ)*cfg.queryMs/1000.0),
		"outbound pace":   math.Inf(1),
	}
	if cfg.geminiRPM > 0 {
		stageCaps["gemini RPM"] = float64(cfg.geminiRPM) / 60.0
	}
	if cfg.waRatePerSec > 0 {
		stageCaps["outbound pace"] = cfg.waRatePerSec
	}
	bottleneck := ""
	minCap := math.Inf(1)
	for k, v := range stageCaps {
		if v < minCap {
			minCap = v
			bottleneck = k
		}
	}

	return simResult{
		name: cfg.name, rate: rate, arrived: int64(n), persisted: persisted,
		turns: turns, aiCalls: aiCalls, outAttempts: outAttempts, outSent: outSent,
		retries: retries, failures: failures,
		p50: percentile(0.50), p95: percentile(0.95), p99: percentile(0.99), maxLat: maxLat,
		backlogMsgs: backlogMsgs, oldestAge: oldest,
		aiBacklog: queuedTurns, outBacklog: outEvents.Len(),
		dbUtil: dbUtil, aiUtil: aiUtil, waUtil: waUtil,
		bottleneck: bottleneck, stageCaps: stageCaps, simDuration: duration,
	}
}

// ─── Legacy as-is model (serial job loop) ────────────────────────────────────

type legacyResult struct {
	rate       float64
	throughput float64
	bottleneck string
	pending    float64
	replyWait  float64
	dbUtil     float64
}

func simulateLegacy(rate, duration float64) legacyResult {
	const (
		dbConns      = 25
		queryMs      = 1.5
		inboundQ     = 13
		eventQ       = 9
		jobQ         = 22
		dispatcherT  = 2.0
		batch        = 20
		eventWorkers = 4
		jobWorkers   = 1 // serial StartBackgroundWorkers loop
		aiServiceS   = 2.5
		waServiceS   = 0.3
		waRate       = 80.0
	)
	eventDur := float64(eventQ)*queryMs/1000.0 + 0.002
	outboxCap := float64(batch) / math.Max(dispatcherT, math.Ceil(float64(batch)/eventWorkers)*eventDur)
	ingestCap := float64(dbConns) / (float64(inboundQ) * queryMs / 1000.0)
	jobCap := float64(jobWorkers) / (float64(jobQ)*queryMs/1000.0 + aiServiceS + waServiceS)
	caps := map[string]float64{"ingest DB pool": ingestCap, "outbox dispatcher": outboxCap, "serial job loop": jobCap, "whatsapp rate": waRate}
	bottleneck := ""
	throughput := math.Inf(1)
	for k, v := range caps {
		if v < throughput {
			throughput = v
			bottleneck = k
		}
	}
	backlog := math.Max(0, rate-throughput) * duration
	replyWait := 0.0
	if rate > throughput {
		replyWait = backlog / throughput
	} else {
		replyWait = 1.0 / throughput
	}
	dbQPS := rate*inboundQ + rate*eventQ + rate*jobQ
	dbUtil := dbQPS / (float64(dbConns) * 1000.0 / queryMs) * 100
	if dbUtil > 100 {
		dbUtil = 100
	}
	return legacyResult{rate: rate, throughput: throughput, bottleneck: bottleneck, pending: backlog, replyWait: replyWait, dbUtil: dbUtil}
}

// ─── Output ──────────────────────────────────────────────────────────────────

func fmtDur(s float64) string {
	switch {
	case s < 0.001:
		return fmt.Sprintf("%.0fms", s*1000)
	case s < 1:
		return fmt.Sprintf("%.0fms", s*1000)
	case s < 90:
		return fmt.Sprintf("%.1fs", s)
	case s < 5400:
		return fmt.Sprintf("%.1fmin", s/60)
	default:
		return fmt.Sprintf("%.1fh", s/3600)
	}
}

func fmtRate(r float64) string {
	if r == math.Trunc(r) {
		return fmt.Sprintf("%.0f", r)
	}
	return fmt.Sprintf("%.1f", r)
}

func printPipeline(r simResult) {
	fmt.Printf("\n[%s] arrival %s msg/s over %s\n", r.name, fmtRate(r.rate), fmtDur(r.simDuration))
	keys := make([]string, 0, len(r.stageCaps))
	for k := range r.stageCaps {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Print("  stage capacities (msg/s):")
	for _, k := range keys {
		v := r.stageCaps[k]
		if math.IsInf(v, 1) {
			fmt.Printf(" %s=off", k)
		} else {
			fmt.Printf(" %s=%.1f", k, v)
		}
	}
	fmt.Printf(" | first bottleneck: %s\n", r.bottleneck)
	fmt.Printf("  accepted=%d persisted=%d turns_completed=%d ai_calls=%d outbound_attempts=%d outbound_sent=%d retries=%d failed=%d\n",
		r.arrived, r.persisted, r.turns, r.aiCalls, r.outAttempts, r.outSent, r.retries, r.failures)
	fmt.Printf("  reply latency (turn+delivery): p50=%s p95=%s p99=%s max=%s\n",
		fmtDur(r.p50), fmtDur(r.p95), fmtDur(r.p99), fmtDur(r.maxLat))
	fmt.Printf("  end backlog: messages=%d oldest_pending=%s queued_turns=%d queued_outbound=%d\n",
		r.backlogMsgs, fmtDur(r.oldestAge), r.aiBacklog, r.outBacklog)
	fmt.Printf("  utilization: DB_pool=%.0f%% gemini_gate=%.0f%% whatsapp=%.0f%%\n", r.dbUtil, r.aiUtil, r.waUtil)
}

func printLegacy(l legacyResult) {
	fmt.Printf("\n[legacy as-is] arrival %s msg/s\n", fmtRate(l.rate))
	fmt.Printf("  max throughput=%.2f replies/s bottleneck=%s backlog=%d reply_wait=%s DB_pool=%.0f%%\n",
		l.throughput, l.bottleneck, int64(l.pending), fmtDur(l.replyWait), l.dbUtil)
}

func main() {
	mode := flag.String("scenario", "all", "all | legacy | pipeline")
	duration := flag.Float64("duration", 300, "simulated seconds per traffic level")
	flag.Parse()

	fmt.Println("Bizup conversation pipeline — load simulation")
	fmt.Println("Simulator predictions only. Not real provider or database measurements.")
	fmt.Println("Implemented defaults: CONVERSATION_WORKERS=8, OUTBOUND_WORKERS=8, DB pool=25,")
	fmt.Println("COALESCE=1.5s, MAX_BATCH=20, GEMINI_MAX_CONCURRENT=16, WHATSAPP_RATE=80/s.")
	fmt.Println("Assumptions: Gemini turn 2.5s, WhatsApp send 0.3s, GEMINI_RPM=600,")
	fmt.Println("transient failures 1% AI and 1% WhatsApp, query cost 1.0ms, 500 active conversations.")
	fmt.Println(strings.Repeat("=", 72))

	rates := []float64{1, 10, 100, 500, 1000, 2000}
	if *mode == "all" || *mode == "legacy" {
		fmt.Println("\nLegacy architecture (serial job loop):")
		for _, rate := range rates {
			printLegacy(simulateLegacy(rate, *duration))
		}
	}
	if *mode == "all" || *mode == "pipeline" {
		cfg := newPipelineConfig()
		for _, rate := range rates {
			printPipeline(simulatePipeline(cfg, rate, *duration))
		}
	}

	// Scale sweep for the pipeline at the 1000 msg/s target: show which
	// configuration change moves the bottleneck without changing latency
	// assumptions.
	if *mode == "all" {
		fmt.Println("\n" + strings.Repeat("-", 72))
		fmt.Println("Pipeline scaling sweep at 1000 msg/s (same latency assumptions):")
		for _, variant := range []struct {
			label string
			edit  func(*simConfig)
		}{
			{"current defaults", func(c *simConfig) {}},
			{"workers=24 gemini=48 rpm=3000 out=24", func(c *simConfig) {
				c.convWorkers = 24
				c.geminiConc = 48
				c.geminiRPM = 3000
				c.outWorkers = 24
			}},
			{"workers=64 gemini=128 rpm=12000 out=64", func(c *simConfig) {
				c.convWorkers = 64
				c.geminiConc = 128
				c.geminiRPM = 12000
				c.outWorkers = 64
			}},
		} {
			cfg := newPipelineConfig()
			variant.edit(&cfg)
			r := simulatePipeline(cfg, 1000, *duration)
			fmt.Printf("  %-42s turns=%d p95=%s oldest=%s bottleneck=%s db=%.0f%%\n",
				variant.label, r.turns, fmtDur(r.p95), fmtDur(r.oldestAge), r.bottleneck, r.dbUtil)
		}
	}

	if *mode == "all" {
		fmt.Println("\n" + strings.Repeat("-", 72))
		fmt.Println("Legacy vs pipeline at 1000 msg/s:")
		legacy := simulateLegacy(1000, *duration)
		cfg := newPipelineConfig()
		pipe := simulatePipeline(cfg, 1000, *duration)
		fmt.Printf("  legacy:   throughput=%.2f/s reply_wait=%s backlog=%d\n", legacy.throughput, fmtDur(legacy.replyWait), int64(legacy.pending))
		fmt.Printf("  pipeline: turns_completed=%d throughput=%.1f turns/s p95=%s backlog=%d oldest=%s\n",
			pipe.turns, float64(pipe.turns)/pipe.simDuration, fmtDur(pipe.p95), pipe.backlogMsgs, fmtDur(pipe.oldestAge))
	}
	_ = os.Stdout
}
