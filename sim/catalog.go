package sim

import "math"

// ---------------------------------------------------------------------------
// 机器：型号、频率档（P-state）、休眠档（C-state）、固定功耗
// ---------------------------------------------------------------------------

func cStates() []CStateDef {
	return []CStateDef{
		{Name: "C0", EnterAfter: 0, WakeupUS: 0, PowerW: 2.0},
		{Name: "C1", EnterAfter: 20, WakeupUS: 2, PowerW: 1.2},
		{Name: "C3", EnterAfter: 120, WakeupUS: 25, PowerW: 0.55},
		{Name: "C6", EnterAfter: 600, WakeupUS: 90, PowerW: 0.18},
		{Name: "C10", EnterAfter: 3000, WakeupUS: 320, PowerW: 0.05},
	}
}

func freqs(dyn ...float64) []FreqLevel {
	mhz := []float64{800, 1200, 1600, 2000, 2400, 2800}
	out := make([]FreqLevel, len(mhz))
	for i := range mhz {
		out[i] = FreqLevel{FreqMHz: mhz[i], DynPowerW: dyn[i]}
	}
	return out
}

func Machines() map[string]*Machine {
	return map[string]*Machine{
		"aurora-8": {
			Name: "aurora-8", Cores: 8, BasePowerW: 18,
			Freqs:   freqs(1.1, 1.9, 3.0, 4.4, 6.1, 8.0),
			CStates: cStates(),
		},
		"borealis-16": {
			Name: "borealis-16", Cores: 16, BasePowerW: 34,
			Freqs:   freqs(0.9, 1.6, 2.5, 3.7, 5.1, 6.8),
			CStates: cStates(),
		},
		"cygnus-32": {
			Name: "cygnus-32", Cores: 32, BasePowerW: 62,
			Freqs:   freqs(0.75, 1.3, 2.1, 3.1, 4.3, 5.7),
			CStates: cStates(),
		},
	}
}

// ---------------------------------------------------------------------------
// 服务：撮合 / 行情推送 / 批量清算
// ---------------------------------------------------------------------------

// profile 把若干 (秒, 相对负载) 关键点做成按天的分段线性曲线。
type profile struct{ t, v []float64 }

func (p profile) at(sec float64) float64 {
	if sec <= p.t[0] {
		return p.v[0]
	}
	n := len(p.t)
	if sec >= p.t[n-1] {
		return p.v[n-1]
	}
	for i := 0; i < n-1; i++ {
		if sec >= p.t[i] && sec < p.t[i+1] {
			f := (sec - p.t[i]) / (p.t[i+1] - p.t[i])
			return p.v[i] + f*(p.v[i+1]-p.v[i])
		}
	}
	return p.v[n-1]
}

// tradingProfile 交易节奏（交易所风格，9:30 开盘 / 11:30-13:00 午休 / 15:00 收盘）。
func tradingProfile() profile {
	return profile{
		t: []float64{0, 8 * 3600, 9 * 3600, 9.5 * 3600, 10 * 3600, 11 * 3600,
			11.5 * 3600, 13 * 3600, 14 * 3600, 15 * 3600, 16 * 3600, 24 * 3600},
		v: []float64{0.02, 0.02, 0.15, 1.0, 0.85, 0.7,
			0.04, 0.15, 0.8, 0.95, 0.12, 0.02},
	}
}

// clearingProfile 清算节奏：盘后 15:30-19:00 才是高峰。
func clearingProfile() profile {
	return profile{
		t: []float64{0, 14 * 3600, 15.5 * 3600, 16.5 * 3600, 18 * 3600, 19 * 3600, 24 * 3600},
		v: []float64{0.01, 0.05, 0.6, 1.0, 0.9, 0.2, 0.01},
	}
}

func rateFunc(peak float64, p profile) func(float64) float64 {
	return func(tSec float64) float64 { return peak * p.at(math.Mod(tSec, 86400)) }
}

func Services() []*Service {
	tp, cp := tradingProfile(), clearingProfile()
	return []*Service{
		{
			Name: "matching", SvcMeanUS: 180, SvcCV: 0.18, SLOP99US: 1200,
			Sensitive: true, Dispatcher: "spread", Color: "#e5484d",
			RateAt: rateFunc(6000, tp),
		},
		{
			Name: "marketdata", SvcMeanUS: 95, SvcCV: 0.35, SLOP99US: 2500,
			Sensitive: true, Dispatcher: "spread", Color: "#3e63dd",
			RateAt: rateFunc(12000, tp),
		},
		{
			Name: "clearing", SvcMeanUS: 1400, SvcCV: 0.6, SLOP99US: 60000,
			Sensitive: false, Dispatcher: "pack", Color: "#30a46c",
			RateAt: rateFunc(1200, cp),
		},
	}
}

// NICRate 网卡中断到达率（次/秒），中断合并后的真实量级，随流量起伏、夜间不断流。
func NICRate(tSec float64) float64 {
	return 20 + 780*tradingProfile().at(math.Mod(tSec, 86400))
}

// ---------------------------------------------------------------------------
// 策略库
// ---------------------------------------------------------------------------

func PolicyEco() *Policy {
	return &Policy{Name: "eco", MaxCState: 4, Governor: "ondemand",
		UpStep: 1, DownStep: 1, TickUS: 5000, DownUtil: 0.35}
}

func PolicyCapC6() *Policy {
	p := PolicyEco()
	p.Name = "cap-c6"
	p.MaxCState = 3 // 禁掉 C10，最深 C6
	return p
}

func PolicyCapC1() *Policy {
	p := PolicyEco()
	p.Name = "cap-c1"
	p.MaxCState = 1 // 只许浅睡
	return p
}

func PolicyFixedTop() *Policy {
	p := PolicyEco()
	p.Name = "fixed-top"
	p.Governor = "fixed"
	p.FixedMHz = 2800
	p.MaxCState = 4
	return p
}

func PolicySpin() *Policy {
	p := PolicyEco()
	p.Name = "spin"
	p.Spin = true
	p.Governor = "fixed"
	p.FixedMHz = 2800
	p.MaxCState = 0
	return p
}

func PolicyBalanced() *Policy {
	p := PolicyEco()
	p.Name = "balanced"
	p.MaxCState = 2 // 最深 C3：唤醒 25us，对 p99 基本无感
	return p
}

func AllPolicies() map[string]*Policy {
	ps := []*Policy{PolicyEco(), PolicyCapC6(), PolicyCapC1(), PolicyFixedTop(), PolicySpin(), PolicyBalanced()}
	m := map[string]*Policy{}
	for _, p := range ps {
		m[p.Name] = p
	}
	return m
}

// Clone 按核分配策略时用，避免多个核共享同一个可写对象。
func (p *Policy) Clone() *Policy { c := *p; return &c }
