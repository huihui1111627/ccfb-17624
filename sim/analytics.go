package sim

import "math"

// AnalyticProjection 是 M/G/c 风格的解析估算，只用于和离散事件仿真对照。
// 明确标注为近似：它不模拟 C-state 逐次唤醒与频率爬升的相关性，
// 而是用「期望唤醒延迟 + 期望排队延迟 + 期望服务延迟」相加。
type AnalyticProjection struct {
	RatePerSec     float64
	OfferedLoad    float64 // ρ = λ * E[S] / c
	Utilization    float64
	MeanWaitUS     float64
	WakePenaltyUS  float64
	MeanServiceUS  float64
	MeanLatencyUS  float64
	EstP99US       float64
	EstCorePowerW  float64
	EstTotalPowerW float64
}

// Project 给定恒定到达率与服务，估算单核平均功耗与端到端延迟。
func Project(m *Machine, svc *Service, pol *Policy, ratePerSec float64, nicPerSec float64) AnalyticProjection {
	c := m.Cores
	svcMean := svc.SvcMeanUS
	// 稳态频率：随利用率落在某档（线性插值）
	rho := ratePerSec * svcMean / 1e6 / float64(c)
	if rho > 0.999 {
		rho = 0.999
	}
	// 频率档位置：利用率越高越接近最高频
	pos := rho * float64(len(m.Freqs)-1)
	lo := int(math.Floor(pos))
	hi := lo + 1
	frac := pos - float64(lo)
	if hi >= len(m.Freqs) {
		hi = len(m.Freqs) - 1
	}
	freq := m.Freqs[lo].FreqMHz + frac*(m.Freqs[hi].FreqMHz-m.Freqs[lo].FreqMHz)
	meanServiceAtFreq := svcMean * m.MaxMHz() / freq

	// 空闲片段平均长度与可达最深档；空闲功耗按各档门槛停留时间加权
	idleFrac := 1 - rho
	wakePenalty := 0.0
	var idleP float64
	{
		// 每核的外部唤醒速率（请求 + 网卡）
		perCoreEvents := ratePerSec/float64(c) + nicPerSec/float64(c)
		// 空闲片段平均长度（秒）
		meanIdleGap := idleFrac / math.Max(perCoreEvents, 1e-9)
		gapUS := meanIdleGap * 1e6
		deepest := 0
		for j := 1; j <= pol.MaxCState && j < len(m.CStates); j++ {
			if gapUS >= float64(m.CStates[j].EnterAfter) {
				deepest = j
			}
		}
		if deepest > 0 {
			wakePenalty = float64(m.CStates[deepest].WakeupUS)
		}
		if pol.Spin || deepest == 0 {
			idleP = m.CStates[0].PowerW
		} else {
			// 间隙服从指数分布（均值 gapUS）。期望在区间 [a,b) 内停留
			// = μ(e^-a/μ - e^-b/μ)，超过门槛 t 的期望停留 = μe^-t/μ。
			mu := gapUS
			bandTime := func(a, b float64) float64 {
				if b <= a {
					return 0
				}
				return mu * (math.Exp(-a/mu) - math.Exp(-b/mu))
			}
			var weighted, covered float64
			prev := 0.0
			// 进入 j 档前停在 j-1 档
			for j := 1; j <= deepest; j++ {
				edge := float64(m.CStates[j].EnterAfter)
				dt := bandTime(prev, edge)
				weighted += dt * m.CStates[j-1].PowerW
				covered += dt
				prev = edge
			}
			// 超过最深档门槛后停在最深档
			tail := mu * math.Exp(-prev/mu)
			weighted += tail * m.CStates[deepest].PowerW
			covered += tail
			if covered > 0 {
				idleP = weighted / covered
			} else {
				idleP = m.CStates[deepest].PowerW
			}
		}
	}

	// M/G/c 等待：Allen-Cunneen 近似
	ca, cs := 1.0, svc.SvcCV
	var waitUS float64
	if rho < 0.98 {
		erlangC := approxErlangC(c, rho)
		waitUS = erlangC / (1 - rho) * (meanServiceAtFreq / 1e6) * (ca*ca + cs*cs) / 2 * 1e6
	} else {
		waitUS = meanServiceAtFreq * 10 // 接近饱和时给一个粗上限
	}

	// 核功耗：忙时按当前频率动态功耗，空闲按各 C-state 停留加权平均
	busyP := m.CStates[0].PowerW + m.Freqs[lo].DynPowerW + frac*(m.Freqs[hi].DynPowerW-m.Freqs[lo].DynPowerW)
	coreP := rho*busyP + idleFrac*idleP
	if pol.Spin {
		coreP = busyP
	}
	totalP := m.BasePowerW + float64(c)*coreP

	meanLat := waitUS + wakePenalty + meanServiceAtFreq
	// p99 粗估：对数正态形态，p99 ≈ mean * 系数（受等待尾部影响随 rho 放大）
	tail := 1.6 + 3.0*rho*rho
	p99 := meanLat * tail
	return AnalyticProjection{
		RatePerSec: ratePerSec, OfferedLoad: rho, Utilization: rho,
		MeanWaitUS: waitUS, WakePenaltyUS: wakePenalty, MeanServiceUS: meanServiceAtFreq,
		MeanLatencyUS: meanLat, EstP99US: p99,
		EstCorePowerW: coreP, EstTotalPowerW: totalP,
	}
}

// approxErlangC 用 Erlang C 公式近似排队概率。
func approxErlangC(c int, rho float64) float64 {
	a := rho * float64(c)
	var sum float64
	term := 1.0
	for k := 0; k < c; k++ {
		sum += term
		term *= a / float64(k+1)
	}
	pcTerm := term // a^c / c!
	return pcTerm / (pcTerm + (1-rho)*sum)
}

// Validation 记录解析估算与仿真结果的偏差，供页面展示。
type Validation struct {
	RatePerSec  float64 `json:"ratePerSec"`
	SimMeanUS   float64 `json:"simMeanUs"`
	AnlyMeanUS  float64 `json:"anlyMeanUs"`
	MeanRelErr  float64 `json:"meanRelErr"`
	SimP99US    float64 `json:"simP99Us"`
	AnlyP99US   float64 `json:"anlyP99Us"`
	SimPowerW   float64 `json:"simPowerW"`
	AnlyPowerW  float64 `json:"anlyPowerW"`
	PowerRelErr float64 `json:"powerRelErr"`
}

func ValidateAgainst(m *Machine, svc *Service, pol *Policy, res *RunResult, ratePerSec, nicPerSec float64) Validation {
	p := Project(m, svc, pol, ratePerSec, nicPerSec)
	v := Validation{
		RatePerSec: ratePerSec,
		SimMeanUS:  res.Latency.MeanUS, AnlyMeanUS: p.MeanLatencyUS,
		SimP99US: res.Latency.P99US, AnlyP99US: p.EstP99US,
		SimPowerW: res.PowerAvgW, AnlyPowerW: p.EstTotalPowerW,
	}
	if res.Latency.MeanUS > 0 {
		v.MeanRelErr = (p.MeanLatencyUS - res.Latency.MeanUS) / res.Latency.MeanUS
	}
	if res.PowerAvgW > 0 {
		v.PowerRelErr = (p.EstTotalPowerW - res.PowerAvgW) / res.PowerAvgW
	}
	return v
}
