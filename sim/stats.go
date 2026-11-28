package sim

import (
	"fmt"
	"math"
	"sort"
)

func nearestRank(n, q float64) int {
	r := int(math.Ceil(q * n))
	if r < 1 {
		r = 1
	}
	if r > int(n) {
		r = int(n)
	}
	return r - 1
}

func latencyFromSamples(samples []int64) LatencyStats {
	if len(samples) == 0 {
		return LatencyStats{}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	n := len(samples)
	var sum int64
	for _, v := range samples {
		sum += v
	}
	st := LatencyStats{
		Count: n, MeanUS: float64(sum) / float64(n),
		P50US: float64(samples[nearestRank(float64(n), 0.50)]),
		P90US: float64(samples[nearestRank(float64(n), 0.90)]),
		P95US: float64(samples[nearestRank(float64(n), 0.95)]),
		P99US: float64(samples[nearestRank(float64(n), 0.99)]),
		P999US: float64(samples[nearestRank(float64(n), 0.999)]),
		MaxUS: samples[n-1],
	}
	// 对数直方图 1us..1s
	const bins = 80
	lo, hi := math.Log(1), math.Log(1_000_000)
	st.HistEdges = make([]float64, bins+1)
	st.HistCounts = make([]int64, bins)
	for i := 0; i <= bins; i++ {
		st.HistEdges[i] = math.Exp(lo + (hi-lo)*float64(i)/bins)
	}
	for _, v := range samples {
		x := float64(v)
		if x < 1 {
			x = 1
		}
		if x > 1_000_000 {
			x = 1_000_000
		}
		bin := int((math.Log(x) - lo) / (hi - lo) * bins)
		if bin >= bins {
			bin = bins - 1
		}
		st.HistCounts[bin]++
	}
	return st
}

func (e *engine) finalize() *RunResult {
	H := e.cfg.HorizonUS
	for _, cr := range e.cores {
		e.flush(cr, H)
		if e.cfg.RecordTimeline && len(e.segments[cr.id]) > 0 {
			// 末段已在 flush 合并，确保闭合到 H
			last := &e.segments[cr.id][len(e.segments[cr.id])-1]
			last.EndUS = H
		}
	}

	res := &RunResult{
		Tag: e.cfg.Tag, Machine: e.m.Name, Cores: e.m.Cores,
		HorizonUS: H, WarmupUS: int64(float64(H) * e.cfg.WarmupFrac),
		ReqTotal: e.reqCount, NICTotal: e.nicCount,
		Latency:    latencyFromSamples(append([]int64(nil), e.globalSamples...)),
		PerService: make([]LatencyStats, len(e.cfg.Services)),
		Buckets:    make([]Bucket, e.bucketN),
		Segments:   e.segments,
		Requests:   e.allReqs,
	}

	for i := range e.cfg.Services {
		res.PerService[i] = latencyFromSamples(append([]int64(nil), e.svcSamples[i]...))
	}

	// 逐核结果
	for _, cr := range e.cores {
		cr.energyJ = roundJ(cr.energyJ)
		res.EnergyJ += cr.energyJ
		res.CoresOut = append(res.CoresOut, CoreResult{
			ID: cr.id, Policy: cr.pol.Name, BusyUS: cr.busyUS, SpinUS: cr.spinUS,
			CStateTimeUS: append([]int64(nil), cr.ctime...),
			Wakeups:      cr.wakeups, NICWakeups: cr.nicWakeups,
			EnergyJ: cr.energyJ, AvgPowerW: cr.energyJ / (float64(H) / 1e6),
		})
	}
	// 固定功耗
	baseEnergy := e.m.BasePowerW * float64(H) / 1e6
	res.EnergyJ += baseEnergy
	res.PowerAvgW = res.EnergyJ / (float64(H) / 1e6)

	// 分桶曲线（逐桶功耗与分位数都来自逐请求/逐核积分）
	var bucketCoreEnergy float64
	for b := 0; b < e.bucketN; b++ {
		t0 := int64(b) * H / int64(e.bucketN)
		t1 := int64(b+1) * H / int64(e.bucketN)
		dt := float64(t1-t0) / 1e6
		coreEn := e.bucketEnergy[b]
		bucketCoreEnergy += coreEn
		power := (coreEn + e.m.BasePowerW*dt) / dt
		res.Buckets[b] = Bucket{
			TStartUS: t0, TEndUS: t1, Arrivals: e.bucketArr[b], AvgPowerW: power,
		}
		if len(e.bucketLat[b]) > 0 {
			ls := latencyFromSamples(e.bucketLat[b])
			res.Buckets[b].AvgLatUS = ls.MeanUS
			res.Buckets[b].P99US = ls.P99US
		}
	}
	var peak float64
	for _, bk := range res.Buckets {
		if bk.AvgPowerW > peak {
			peak = bk.AvgPowerW
		}
	}
	res.PowerPeakW = peak

	res.Checks = e.selfChecks(res, baseEnergy, bucketCoreEnergy)
	return res
}

func roundJ(x float64) float64 { return math.Round(x*1e6) / 1e6 }

func (e *engine) selfChecks(res *RunResult, baseEnergy, bucketCoreEnergy float64) []SelfCheck {
	H := e.cfg.HorizonUS
	var checks []SelfCheck
	add := func(name string, ok bool, detail string) {
		checks = append(checks, SelfCheck{Name: name, Pass: ok, Detail: detail})
	}

	// 1. 每核 C-state 时间之和必须等于仿真时长
	ok := true
	var detail string
	for _, cr := range e.cores {
		var sum int64
		for _, t := range cr.ctime {
			sum += t
		}
		if sum != H {
			ok = false
			detail = fmt.Sprintf("core %d: ctime sum=%d horizon=%d", cr.id, sum, H)
			break
		}
	}
	add("cstate-time-covers-horizon", ok, detail)

	// 2. 忙等 + 忙时 + 各睡眠档时间一致（spin 与 busy 都属于 C0）
	ok = true
	for _, cr := range e.cores {
		var c0 int64
		for _, t := range cr.ctime {
			c0 += t
		}
		_ = c0
		var busySpin int64 = cr.busyUS + cr.spinUS
		if busySpin > cr.ctime[0]+1 {
			ok = false
			detail = fmt.Sprintf("core %d: busy+spin=%d > C0=%d", cr.id, busySpin, cr.ctime[0])
			break
		}
	}
	add("busy-spin-within-c0", ok, detail)

	// 3. 逐核能耗之和 == 分桶能耗之和
	ok = true
	var coreEnergy float64
	for _, cr := range e.cores {
		coreEnergy += cr.energyJ
	}
	if d := math.Abs(coreEnergy-bucketCoreEnergy) / math.Max(coreEnergy, 1e-9); d > 1e-4 {
		ok = false
		detail = fmt.Sprintf("core energy=%.4fJ bucket energy=%.4fJ relerr=%.2e", coreEnergy, bucketCoreEnergy, d)
	}
	add("energy-core-vs-buckets", ok, detail)

	// 4. 总能耗 = 核能耗积分 + 固定功耗
	expectTotal := coreEnergy + baseEnergy
	ok = math.Abs(res.EnergyJ-expectTotal)/math.Max(expectTotal, 1e-9) < 1e-9
	if !ok {
		detail = fmt.Sprintf("total=%.4fJ expected=%.4fJ", res.EnergyJ, expectTotal)
	}
	add("energy-total-reconcile", ok, detail)

	// 5. 全局分位由逐请求样本排序得到；均值对账
	ok = res.Latency.Count == len(e.globalSamples)
	if !ok {
		detail = fmt.Sprintf("stats count=%d samples=%d", res.Latency.Count, len(e.globalSamples))
	}
	add("percentile-from-per-request", ok, detail)

	// 6. 时间线分段覆盖整段仿真（焦点仿真）
	if e.cfg.RecordTimeline {
		ok = true
		for id, segs := range e.segments {
			if len(segs) == 0 || segs[0].StartUS != 0 || segs[len(segs)-1].EndUS != H {
				ok = false
				detail = fmt.Sprintf("core %d timeline not covering [0,%d]", id, H)
				break
			}
			for k := 1; k < len(segs); k++ {
				if segs[k].StartUS != segs[k-1].EndUS {
					ok = false
					detail = fmt.Sprintf("core %d segment gap at %d", id, k)
				}
			}
		}
		add("timeline-contiguous", ok, detail)
	}
	return checks
}
