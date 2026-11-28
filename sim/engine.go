package sim

import (
	"math"
	"sort"
)

type evtKind int

const (
	evtArrival evtKind = iota
	evtWake
	evtComplete
	evtIdleCheck
	evtFreqTick
	evtNIC
)

type event struct {
	when    int64
	kind    evtKind
	core    int
	svc     int
	reqID   int64
	gen     int64
	nic     bool
	compGen int64
}

// ---------------------------------------------------------------------------
// 非齐次泊松到达源：按区间取 λ(t)，区间内泊松计数 + 均匀抖动
// ---------------------------------------------------------------------------

type arrivalSource struct {
	svc        int
	rng        *RNG
	rate       func(float64) float64
	offsetUS   int64
	horizon    int64
	tailUS     int64
	intervalUS int64
	buf        []int64
	i          int
	nextUS     int64
	intervalT0 int64
}

func newArrivalSource(svc int, rng *RNG, rate func(float64) float64, horizon, tail, offset int64) *arrivalSource {
	iv := int64(1_000_000)
	if h := horizon / 50; h < iv {
		iv = h
	}
	if iv < 1 {
		iv = 1
	}
	a := &arrivalSource{svc: svc, rng: rng, rate: rate, offsetUS: offset, horizon: horizon, tailUS: tail, intervalUS: iv, nextUS: math.MaxInt64}
	a.fill(0)
	return a
}

func (a *arrivalSource) fill(t0 int64) {
	a.intervalT0 = t0
	t1 := t0 + a.intervalUS
	if t1 > a.horizon {
		t1 = a.horizon
	}
	dtSec := float64(t1-t0) / 1e6
	lambda := a.rate(float64(a.offsetUS+t0)/1e6) * dtSec
	n := a.rng.Poisson(lambda)
	a.buf = a.buf[:0]
	for k := 0; k < n; k++ {
		us := t0 + int64(a.rng.Float64()*float64(t1-t0))
		if us < a.horizon-a.tailUS {
			a.buf = append(a.buf, us)
		}
	}
	sort.Slice(a.buf, func(i, j int) bool { return a.buf[i] < a.buf[j] })
	a.i = 0
}

func (a *arrivalSource) next() int64 {
	for a.i >= len(a.buf) {
		t0 := a.intervalT0 + a.intervalUS
		if t0 >= a.horizon {
			return math.MaxInt64
		}
		a.fill(t0)
	}
	v := a.buf[a.i]
	a.i++
	return v
}

// ---------------------------------------------------------------------------
// 核运行时状态
// ---------------------------------------------------------------------------

type coreRT struct {
	id        int
	pol       *Policy
	c         int
	idleSince int64
	freqIdx   int
	targetIdx int
	running   *Request
	queue     []*Request
	gen       int64

	// 唤醒中：wakeDoneUS>0 表示核正在从 c 档唤醒、该时刻就绪。
	// 唤醒期间再到的请求按剩余时间（wakeDoneUS-now）计费，不重复排唤醒事件。
	wakeDoneUS int64

	busyUS     int64
	spinUS     int64
	ctime      []int64
	wakeups    int64
	nicWakeups int64
	energyJ    float64

	utilEWMA float64
	hasEWMA  bool
	lastTick int64
	lastBusy int64
	lastC0   int64 // 上次 tick 时的累计 C0（醒着）时长

	segStart int64
	segC     int
	segFreq  int
	segBusy  bool
	segSpin  bool
}

type engine struct {
	cfg   *RunConfig
	rng   *RNG
	q     *eventQueue
	cores []*coreRT
	m     *Machine

	sources []*arrivalSource
	nicNext int64
	nicRR   int

	globalSamples []int64
	svcSamples    [][]int64
	allReqs       []Request
	reqCount      int64
	nicCount      int64
	nicWakeCount  int64

	bucketN      int
	bucketEnergy []float64
	bucketArr    []int64
	bucketLat    [][]int64

	segments [][]Segment
}

// Run 执行一次完整离散事件仿真。
func Run(cfg *RunConfig) *RunResult {
	m := cfg.Machine
	nb := cfg.Buckets
	if nb <= 0 {
		nb = 288
	}
	e := &engine{
		cfg:          cfg,
		rng:          NewRNG(cfg.Seed),
		m:            m,
		bucketN:      nb,
		bucketEnergy: make([]float64, nb),
		bucketArr:    make([]int64, nb),
		bucketLat:    make([][]int64, nb),
	}
	e.q = newEventQueue(cfg.HorizonUS)

	// 尾部留白：保证所有请求在 horizon 内完成。
	tail := int64(20_000)
	for _, s := range cfg.Services {
		if int64(s.SvcMeanUS*4) > tail {
			tail = int64(s.SvcMeanUS * 4)
		}
	}

	for id := 0; id < m.Cores; id++ {
		pol := cfg.CorePolicies[id]
		cr := &coreRT{id: id, pol: pol, c: 0, idleSince: 0, ctime: make([]int64, len(m.CStates)), segStart: 0, segC: 0}
		if pol.Spin {
			// 忙等保活：常驻 C0、最高频
			top := len(m.Freqs) - 1
			cr.freqIdx, cr.targetIdx, cr.segFreq = top, top, top
			cr.segSpin = true
		} else if pol.Governor == "fixed" {
			cr.freqIdx = e.freqIndexFor(pol.FixedMHz)
			cr.targetIdx = cr.freqIdx
			cr.segFreq = cr.freqIdx
		}
		e.cores = append(e.cores, cr)
		if cfg.RecordTimeline {
			e.segments = append(e.segments, make([]Segment, 0, 4096))
		} else {
			e.segments = append(e.segments, nil)
		}
	}
	e.svcSamples = make([][]int64, len(cfg.Services))

	for sid, s := range cfg.Services {
		src := newArrivalSource(sid, e.rng, s.RateAt, cfg.HorizonUS, tail, cfg.StartOffsetUS)
		e.sources = append(e.sources, src)
		if t := src.next(); t < cfg.HorizonUS {
			e.q.push(&event{when: t, kind: evtArrival, core: -1, svc: sid})
		}
	}
	e.nicNext = e.nextNIC(0)
	if e.nicNext < cfg.HorizonUS {
		e.q.push(&event{when: e.nicNext, kind: evtNIC, core: -1})
	}
	for _, cr := range e.cores {
		if !cr.pol.Spin {
			cr.gen++
			e.q.push(&event{when: m.CStates[1].EnterAfter, kind: evtIdleCheck, core: cr.id, gen: cr.gen})
		}
	}
	// 单一全局 DVFS tick：一个事件扫描所有核（真实 governor 也是周期性全局扫描）
	e.q.push(&event{when: tickUS, kind: evtFreqTick, core: -1})

	for {
		ev := e.q.pop()
		if ev == nil {
			break
		}
		if ev.when >= cfg.HorizonUS {
			continue
		}
		switch ev.kind {
		case evtArrival:
			e.onArrival(ev)
		case evtNIC:
			e.onNIC(ev)
		case evtWake:
			e.onWake(ev)
		case evtComplete:
			e.onComplete(ev)
		case evtIdleCheck:
			e.onIdleCheck(ev)
		case evtFreqTick:
			e.onFreqTick(ev)
		}
	}

	return e.finalize()
}

func (e *engine) freqIndexFor(mhz float64) int {
	if mhz <= 0 {
		return len(e.m.Freqs) - 1
	}
	best := 0
	for i, f := range e.m.Freqs {
		if math.Abs(f.FreqMHz-mhz) < math.Abs(e.m.Freqs[best].FreqMHz-mhz) {
			best = i
		}
	}
	return best
}

func (e *engine) bucketOf(us int64) int {
	b := int(us * int64(e.bucketN) / e.cfg.HorizonUS)
	if b >= e.bucketN {
		b = e.bucketN - 1
	}
	if b < 0 {
		b = 0
	}
	return b
}

// powerW 计算核在给定状态下的瞬时功耗。
func (e *engine) powerW(c *coreRT, state, freqIdx int, busy, spin bool) float64 {
	if state > 0 {
		return e.m.CStates[state].PowerW
	}
	w := e.m.CStates[0].PowerW
	if busy || spin {
		w += e.m.Freqs[freqIdx].DynPowerW
	}
	return w
}

// flush 把核从 segStart 到 now 的状态积分掉（时间统计、分段、能耗、分桶）。
func (e *engine) flush(c *coreRT, now int64) {
	if now <= c.segStart {
		return
	}
	start := c.segStart
	power := e.powerW(c, c.segC, c.segFreq, c.segBusy, c.segSpin)
	b0, b1 := e.bucketOf(start), e.bucketOf(now - 1)
	if b0 == b1 {
		dt := now - start
		en := power * float64(dt) / 1e6
		c.energyJ += en
		e.bucketEnergy[b0] += en
	} else {
		// 状态长时间不变（如夜间深睡）会跨多个桶，逐桶切开积分
		t := start
		for b := b0; b <= b1; b++ {
			boundary := (int64(b+1) * e.cfg.HorizonUS) / int64(e.bucketN)
			end := now
			if b < b1 {
				end = boundary
			}
			en := power * float64(end-t) / 1e6
			c.energyJ += en
			e.bucketEnergy[b] += en
			t = end
		}
	}
	c.ctime[c.segC] += now - start
	if c.segBusy {
		c.busyUS += now - start
	}
	if c.segSpin {
		c.spinUS += now - start
	}
	if e.cfg.RecordTimeline {
		if len(e.segments[c.id]) > 0 {
			last := &e.segments[c.id][len(e.segments[c.id])-1]
			if last.C == c.segC && last.FreqIdx == c.segFreq && last.Busy == c.segBusy && last.Spin == c.segSpin {
				last.EndUS = now
				c.segStart = now
				return
			}
		}
		e.segments[c.id] = append(e.segments[c.id], Segment{
			StartUS: start, EndUS: now, C: c.segC, FreqIdx: c.segFreq, Busy: c.segBusy, Spin: c.segSpin,
		})
	}
	c.segStart = now
}

// setState 切换状态并刷新分段键。
func (e *engine) setState(c *coreRT, now int64, newC, newFreq int, busy, spin bool) {
	e.flush(c, now)
	c.c = newC
	c.freqIdx = newFreq
	c.segC = newC
	c.segFreq = newFreq
	c.segBusy = busy
	c.segSpin = spin
}

// ---------------------------------------------------------------------------
// 事件处理
// ---------------------------------------------------------------------------

func (e *engine) onArrival(ev *event) {
	sid := ev.svc
	s := e.cfg.Services[sid]
	req := &Request{
		ID: e.reqCount, ServiceID: sid, ArrivalUS: ev.when,
		SvcUS: int64(e.rng.Lognormal(s.SvcMeanUS, s.SvcCV)),
	}
	e.reqCount++
	b := e.bucketOf(ev.when)
	e.bucketArr[b]++

	core := e.pickCore(sid)
	cr := e.cores[core]
	if cr.c > 0 {
		// 核在睡
		if cr.wakeDoneUS > 0 {
			// 已在唤醒过程中：只承担剩余唤醒时间，不重复触发唤醒
			remain := cr.wakeDoneUS - ev.when
			if remain < 0 {
				remain = 0
			}
			req.WakeUS += remain
			cr.queue = append(cr.queue, req)
		} else {
			// 首次唤醒：整段唤醒延迟，安排唤醒事件
			req.WakeUS += e.m.CStates[cr.c].WakeupUS
			cr.queue = append(cr.queue, req)
			cr.wakeups++
			cr.wakeDoneUS = ev.when + e.m.CStates[cr.c].WakeupUS
			cr.gen++
			e.q.push(&event{
				when: cr.wakeDoneUS, kind: evtWake, core: core, gen: cr.gen,
			})
		}
	} else if cr.running != nil {
		cr.queue = append(cr.queue, req)
	} else {
		e.startRequest(cr, req, ev.when)
	}

	if t := e.sources[sid].next(); t < e.cfg.HorizonUS {
		e.q.push(&event{when: t, kind: evtArrival, core: -1, svc: sid})
	}
}

func (e *engine) pickCore(sid int) int {
	elig := e.cfg.Placement[sid]
	best := elig[0]
	bestScore := math.MaxFloat64
	for _, id := range elig {
		cr := e.cores[id]
		var score float64
		switch e.cfg.Services[sid].Dispatcher {
		case "pack":
			if cr.c > 0 {
				score = 1e9 + float64(e.m.CStates[cr.c].WakeupUS)*20 + float64(len(cr.queue))*1000
			} else {
				score = float64(len(cr.queue)) * 1000
				if cr.running == nil {
					score -= 1
				}
			}
		default: // spread：轻微惩罚已忙核，休眠惩罚只按唤醒延迟
			if cr.c > 0 {
				score = 1e6 + float64(e.m.CStates[cr.c].WakeupUS)*2 + float64(len(cr.queue))*1000
			} else {
				score = float64(len(cr.queue)) * 1000
				if cr.running == nil {
					score -= 1
				}
			}
		}
		score += e.rng.Float64() // 平局随机
		if score < bestScore {
			bestScore, best = score, id
		}
	}
	return best
}

func (e *engine) startRequest(cr *coreRT, req *Request, now int64) {
	cr.running = req
	req.Core = cr.id
	req.StartUS = now
	req.QueueUS = now - req.ArrivalUS
	if cr.c > 0 {
		// 不应发生：start 前必须已在 C0
		req.WakeUS += e.m.CStates[cr.c].WakeupUS
		e.setState(cr, now, 0, cr.freqIdx, false, cr.pol.Spin)
		cr.idleSince = now
	}
	e.setState(cr, now, 0, cr.freqIdx, true, false)
	if cr.pol.Governor == "ondemand" && !cr.pol.Spin {
		cr.targetIdx = len(e.m.Freqs) - 1
	}
	dur := int64(math.Round(float64(req.SvcUS) * e.m.MaxMHz() / e.m.Freqs[cr.freqIdx].FreqMHz))
	if dur < 1 {
		dur = 1
	}
	req.EndUS = now + dur
	req.CompGen++
	e.q.push(&event{when: req.EndUS, kind: evtComplete, core: cr.id, reqID: req.ID, compGen: req.CompGen})
}

func (e *engine) onWake(ev *event) {
	cr := e.cores[ev.core]
	if ev.gen != cr.gen || cr.c == 0 {
		return
	}
	// 唤醒动作计数（请求导致的唤醒在 onArrival 已计入 wakeups；这里只补网卡中断）
	if ev.nic {
		cr.nicWakeups++
		e.nicWakeCount++
	}
	freqIdx := cr.freqIdx
	target := freqIdx
	if cr.pol.Governor == "fixed" || cr.pol.Spin {
		freqIdx = e.freqIndexFor(cr.pol.FixedMHz)
		target = freqIdx
	} else {
		target = len(e.m.Freqs) - 1
	}
	e.setState(cr, ev.when, 0, freqIdx, false, cr.pol.Spin)
	cr.idleSince = ev.when
	cr.wakeDoneUS = 0
	cr.targetIdx = target
	if len(cr.queue) > 0 {
		req := cr.queue[0]
		cr.queue = cr.queue[1:]
		e.startRequest(cr, req, ev.when)
	} else {
		cr.gen++
		e.q.push(&event{when: ev.when + e.m.CStates[1].EnterAfter, kind: evtIdleCheck, core: cr.id, gen: cr.gen})
	}
}

func (e *engine) onComplete(ev *event) {
	cr := e.cores[ev.core]
	if cr.running == nil || cr.running.ID != ev.reqID || ev.compGen != cr.running.CompGen {
		return // 频率变化后重排过，旧完成事件作废
	}
	req := cr.running
	cr.running = nil
	e.setState(cr, ev.when, 0, cr.freqIdx, false, cr.pol.Spin)
	cr.idleSince = ev.when

	// 逐请求统计（warmup 内的不进样本，但请求照常处理）
	if ev.when <= e.cfg.HorizonUS && req.ArrivalUS >= int64(float64(e.cfg.HorizonUS)*e.cfg.WarmupFrac) {
		lat := ev.when - req.ArrivalUS
		e.globalSamples = append(e.globalSamples, lat)
		e.svcSamples[req.ServiceID] = append(e.svcSamples[req.ServiceID], lat)
		b := e.bucketOf(req.ArrivalUS)
		e.bucketLat[b] = append(e.bucketLat[b], lat)
		if e.cfg.RecordRequests {
			req.EndUS = ev.when
			e.allReqs = append(e.allReqs, *req)
		}
	}

	if len(cr.queue) > 0 {
		next := cr.queue[0]
		cr.queue = cr.queue[1:]
		e.startRequest(cr, next, ev.when)
	} else if !cr.pol.Spin {
		cr.gen++
		e.q.push(&event{when: ev.when + e.m.CStates[1].EnterAfter, kind: evtIdleCheck, core: cr.id, gen: cr.gen})
	}
}

func (e *engine) onIdleCheck(ev *event) {
	cr := e.cores[ev.core]
	// 不拒绝浅睡态：idle check 既负责 C0→C1，也负责 C1→C3→C6→C10 逐级加深。
	// 请求/中断唤醒时 gen 已递增，旧的加深检查在此自动作废。
	if ev.gen != cr.gen || cr.running != nil || cr.pol.Spin {
		return
	}
	idleFor := ev.when - cr.idleSince
	deepest := cr.c
	for j := cr.c + 1; j <= cr.pol.MaxCState && j < len(e.m.CStates); j++ {
		if idleFor >= e.m.CStates[j].EnterAfter {
			deepest = j
		}
	}
	if deepest > cr.c {
		e.setState(cr, ev.when, deepest, cr.freqIdx, false, false)
	}
	// 找下一个尚未达到的门槛，安排后续加深检查；已到策略允许的最深档则不再排
	next := -1
	for j := deepest + 1; j <= cr.pol.MaxCState && j < len(e.m.CStates); j++ {
		if e.m.CStates[j].EnterAfter > idleFor {
			next = j
			break
		}
	}
	if next < 0 {
		return
	}
	cr.gen++
	e.q.push(&event{when: cr.idleSince + e.m.CStates[next].EnterAfter, kind: evtIdleCheck, core: cr.id, gen: cr.gen})
}

// tickUS 是全局 DVFS 扫描周期（us）。
const tickUS int64 = 5000

// onFreqTick 全局 tick：一个事件扫描全部核的频率状态机。
func (e *engine) onFreqTick(ev *event) {
	now := ev.when
	for _, cr := range e.cores {
		if cr.pol.Spin || cr.c != 0 {
			// 忙等核频率恒定；睡核功耗与频率无关，重置基准避免醒来后利用率被稀释
			cr.lastTick = now
			cr.lastBusy = cr.busyUS
			cr.lastC0 = cr.ctime[0]
			continue
		}
		// 利用率口径：醒着（C0）时段里的忙时占比——与真实 governor 一致，
		// 睡眠时间不计入分母，否则低负载核会被错误地压在最低频。
		var util float64
		if cr.lastTick > 0 {
			c0dt := cr.ctime[0] - cr.lastC0
			if c0dt > 0 {
				util = float64(cr.busyUS-cr.lastBusy) / float64(c0dt)
				if util > 1 {
					util = 1
				}
			}
		}
		cr.lastTick = now
		cr.lastBusy = cr.busyUS
		cr.lastC0 = cr.ctime[0]
		if cr.hasEWMA {
			cr.utilEWMA = 0.6*cr.utilEWMA + 0.4*util
		} else {
			cr.utilEWMA = util
			cr.hasEWMA = true
		}

		oldFreq := cr.freqIdx
		switch {
		case cr.pol.Governor == "fixed":
			cr.targetIdx = e.freqIndexFor(cr.pol.FixedMHz)
		default:
			// ondemand：利用率映射到目标频率档，逐 tick 爬升/回落
			desired := int(math.Round(cr.utilEWMA * float64(len(e.m.Freqs)-1)))
			if desired < 0 {
				desired = 0
			}
			if desired > len(e.m.Freqs)-1 {
				desired = len(e.m.Freqs) - 1
			}
			// 利用率仍高于降频门限时不允许下调，只上调或保持
			if cr.utilEWMA > cr.pol.DownUtil {
				if desired > cr.targetIdx {
					cr.targetIdx = desired
				}
			} else {
				cr.targetIdx = desired
			}
		}
		nf := cr.freqIdx
		if cr.targetIdx > nf {
			nf += cr.pol.UpStep
			if nf > cr.targetIdx {
				nf = cr.targetIdx
			}
		} else if cr.targetIdx < nf {
			nf -= cr.pol.DownStep
			if nf < cr.targetIdx {
				nf = cr.targetIdx
			}
		}
		if nf != oldFreq {
			e.setState(cr, now, 0, nf, cr.running != nil, false)
			// 频率变了，按剩余工作量重排完成事件（旧事件靠 CompGen 作废）
			if cr.running != nil {
				req := cr.running
				remain := req.EndUS - now
				newRemain := int64(math.Round(float64(remain) * e.m.Freqs[oldFreq].FreqMHz / e.m.Freqs[nf].FreqMHz))
				if newRemain < 1 {
					newRemain = 1
				}
				req.EndUS = now + newRemain
				req.CompGen++
				e.q.push(&event{when: req.EndUS, kind: evtComplete, core: cr.id, reqID: req.ID, compGen: req.CompGen})
			}
		}
	}
	// 排下一次全局 tick
	next := now + tickUS
	if next < e.cfg.HorizonUS {
		e.q.push(&event{when: next, kind: evtFreqTick, core: -1})
	}
}

func (e *engine) nextNIC(now int64) int64 {
	if e.cfg.NICRateAt == nil {
		return math.MaxInt64
	}
	rate := e.cfg.NICRateAt(float64(e.cfg.StartOffsetUS+now) / 1e6)
	if rate <= 0 {
		return math.MaxInt64
	}
	return now + int64(e.rng.Exp(1e6/rate))
}

func (e *engine) onNIC(ev *event) {
	e.nicCount++
	id := e.nicRR % e.m.Cores
	e.nicRR++
	cr := e.cores[id]
	if cr.c > 0 {
		if cr.wakeDoneUS > 0 {
			// 已在被请求唤醒，中断不重复触发
		} else {
			// 中断唤醒睡着的核，没有附带请求
			cr.nicWakeups++
			e.nicWakeCount++
			cr.wakeDoneUS = ev.when + e.m.CStates[cr.c].WakeupUS
			cr.gen++
			e.q.push(&event{when: cr.wakeDoneUS, kind: evtWake, core: id, gen: cr.gen, nic: true})
		}
	} else if cr.running == nil {
		// 已醒且空闲：刷新空闲计时，推迟入睡
		cr.idleSince = ev.when
	}
	t := e.nextNIC(ev.when)
	e.nicNext = t
	if t < e.cfg.HorizonUS {
		e.q.push(&event{when: t, kind: evtNIC, core: -1})
	}
}
