package sim

import (
	"fmt"
	"math"
)

// uniformPolicies 给每核同一条策略（各自克隆，互不共享）。
func uniformPolicies(m *Machine, p *Policy) []*Policy {
	out := make([]*Policy, m.Cores)
	for i := range out {
		out[i] = p.Clone()
	}
	return out
}

func allCores(m *Machine) []int {
	out := make([]int, m.Cores)
	for i := range out {
		out[i] = i
	}
	return out
}

func findService(list []*Service, name string) *Service {
	for _, s := range list {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// withConstRate 返回一条恒定到达率的服务副本（负载扫描用）。
func withConstRate(s *Service, ratePerSec float64) *Service {
	c := *s
	c.RateAt = func(float64) float64 { return ratePerSec }
	return &c
}

// ScaledServices 返回速率整体乘以 scale 的服务副本（控制仿真规模用）。
func ScaledServices(svcs []*Service, scale float64) []*Service {
	out := make([]*Service, len(svcs))
	for i, s := range svcs {
		c := *s
		rf := s.RateAt
		c.RateAt = func(t float64) float64 { return rf(t) * scale }
		out[i] = &c
	}
	return out
}

// DailyConfig 一整天（86400s 虚拟时间）的仿真配置。
func DailyConfig(m *Machine, svcs []*Service, policy *Policy, seed uint64) *RunConfig {
	place := make([][]int, len(svcs))
	for i := range place {
		place[i] = allCores(m)
	}
	return &RunConfig{
		Tag: "daily-" + m.Name + "-" + policy.Name,
		Machine: m, Services: svcs, Placement: place,
		CorePolicies: uniformPolicies(m, policy),
		HorizonUS:    86400 * 1_000_000,
		WarmupFrac:   0.02, Seed: seed, NICRateAt: NICRate,
		RecordTimeline: false, RecordRequests: false, Buckets: 288,
	}
}

// WindowConfig 一天中的一个窗口（如 9:00-15:00 含午休），速率按真实时刻求值。
func WindowConfig(tag string, m *Machine, svcs []*Service, policy *Policy, startHour, hours float64, seed uint64) *RunConfig {
	place := make([][]int, len(svcs))
	for i := range place {
		place[i] = allCores(m)
	}
	return &RunConfig{
		Tag: tag, Machine: m, Services: svcs, Placement: place,
		CorePolicies:  uniformPolicies(m, policy),
		HorizonUS:     int64(hours * 3600 * 1_000_000),
		StartOffsetUS: int64(startHour * 3600 * 1_000_000),
		WarmupFrac:    0.03, Seed: seed, NICRateAt: NICRate,
		RecordTimeline: false, RecordRequests: false, Buckets: int(hours * 12),
	}
}

// FocusConfig 取午休 13:00 的低负载窗口，保留逐核时间线与逐请求明细。
func FocusConfig(m *Machine, svc *Service, policy *Policy, seed uint64) *RunConfig {
	low := svc.RateAt(13 * 3600)
	s := withConstRate(svc, low)
	place := [][]int{allCores(m)}
	H := int64(120_000) // 120 ms
	return &RunConfig{
		Tag: "focus-" + svc.Name + "-" + policy.Name,
		Machine: m, Services: []*Service{s}, Placement: place,
		CorePolicies: uniformPolicies(m, policy),
		HorizonUS:    H, WarmupFrac: 0.1, Seed: seed,
		NICRateAt: func(float64) float64 { return NICRate(13 * 3600) },
		RecordTimeline: true, RecordRequests: true, Buckets: 120,
	}
}

// SweepConfig 恒定到达率扫描点。时长随速率自适应，保证低负载也有足够样本。
func SweepConfig(m *Machine, svc *Service, policy *Policy, ratePerSec float64, seed uint64) *RunConfig {
	s := withConstRate(svc, ratePerSec)
	// 目标约 10 万请求；封顶 60s，下限 2s
	wantSec := 100000.0 / ratePerSec
	sec := math.Min(60, math.Max(2, wantSec))
	H := int64(sec * 1_000_000)
	return &RunConfig{
		Tag: "sweep", Machine: m, Services: []*Service{s},
		Placement:      [][]int{allCores(m)},
		CorePolicies:   uniformPolicies(m, policy),
		HorizonUS:      H, WarmupFrac: 0.1, Seed: seed,
		NICRateAt:      func(float64) float64 { return 300 },
		RecordTimeline: false, RecordRequests: false, Buckets: 120,
	}
}

// SpinVariant 在前 n 个核上用忙等策略，其余用基线策略。
func SpinVariant(m *Machine, base *Policy, n int) []*Policy {
	out := make([]*Policy, m.Cores)
	for i := range out {
		if i < n {
			out[i] = PolicySpin()
		} else {
			out[i] = base.Clone()
		}
	}
	return out
}

// SweepRates 覆盖低负载到饱和的扫描速率（每秒请求数）。
func SweepRates() []float64 {
	return []float64{200, 500, 1000, 2000, 4000, 8000, 12000, 18000, 24000, 30000, 36000, 42000}
}

// ---------------------------------------------------------------------------
// 混部方案（borealis-16：撮合敏感 + 清算不敏感）
// ---------------------------------------------------------------------------

type ColoPlan struct {
	Name      string
	Desc      string
	Policies  []*Policy
	Placement [][]int // [serviceID] -> cores；service 0=matching, 1=clearing
}

func ColoPlans(m *Machine, svcMatch, svcClear *Service) []ColoPlan {
	n := m.Cores
	half := n / 2
	eco, bal, capC1 := PolicyEco(), PolicyBalanced(), PolicyCapC1()
	spin := PolicySpin()

	plans := make([]ColoPlan, 0)

	// A：默认节能，全核混摊
	a := make([]*Policy, n)
	for i := range a {
		a[i] = eco.Clone()
	}
	plans = append(plans, ColoPlan{
		Name: "A-shared-eco", Desc: "全核 eco，两服务共享所有核",
		Policies: a, Placement: [][]int{allCores(m), allCores(m)},
	})

	// B：前半忙等专给撮合，后半 eco 给清算
	b := make([]*Policy, n)
	for i := range b {
		if i < half {
			b[i] = spin.Clone()
		} else {
			b[i] = eco.Clone()
		}
	}
	plans = append(plans, ColoPlan{
		Name: "B-partition-spin", Desc: fmt.Sprintf("前 %d 核忙等专跑撮合，后 %d 核 eco 跑清算", half, n-half),
		Policies: b, Placement: [][]int{seq(0, half), seq(half, n)},
	})

	// C：前半 balanced（限 C3）给撮合，后半 eco 清算
	c := make([]*Policy, n)
	for i := range c {
		if i < half {
			c[i] = bal.Clone()
		} else {
			c[i] = eco.Clone()
		}
	}
	plans = append(plans, ColoPlan{
		Name: "C-partition-balanced", Desc: fmt.Sprintf("前 %d 核 balanced(限C3) 跑撮合，后 %d 核 eco 跑清算", half, n-half),
		Policies: c, Placement: [][]int{seq(0, half), seq(half, n)},
	})

	// D：前半 cap-c1 撮合，后半 eco 清算
	d := make([]*Policy, n)
	for i := range d {
		if i < half {
			d[i] = capC1.Clone()
		} else {
			d[i] = eco.Clone()
		}
	}
	plans = append(plans, ColoPlan{
		Name: "D-partition-capc1", Desc: fmt.Sprintf("前 %d 核 cap-c1 跑撮合，后 %d 核 eco 跑清算", half, n-half),
		Policies: d, Placement: [][]int{seq(0, half), seq(half, n)},
	})

	// E：撮合独占 10 核 balanced，清算压到 6 核 eco
	e := make([]*Policy, n)
	for i := 0; i < 10; i++ {
		e[i] = bal.Clone()
	}
	for i := 10; i < n; i++ {
		e[i] = eco.Clone()
	}
	plans = append(plans, ColoPlan{
		Name: "E-10bal-6eco", Desc: "10 核 balanced 跑撮合，6 核 eco 跑清算（撮合优先）",
		Policies: e, Placement: [][]int{seq(0, 10), seq(10, n)},
	})
	return plans
}

func seq(a, b int) []int {
	out := make([]int, b-a)
	for i := range out {
		out[i] = a + i
	}
	return out
}

// ColoRunConfig 把混部方案落成可执行配置（全天）。
func ColoRunConfig(m *Machine, svcs []*Service, plan ColoPlan, seed uint64) *RunConfig {
	return &RunConfig{
		Tag: "colo-" + plan.Name, Machine: m, Services: svcs,
		Placement: plan.Placement, CorePolicies: plan.Policies,
		HorizonUS: 86400 * 1_000_000, WarmupFrac: 0.02, Seed: seed,
		NICRateAt: NICRate, Buckets: 288,
	}
}

// ColoRunConfigWindow 混部方案的窗口版（测试用，含午休的 9:00-15:00）。
func ColoRunConfigWindow(m *Machine, svcs []*Service, plan ColoPlan, seed uint64) *RunConfig {
	return &RunConfig{
		Tag: "colo-" + plan.Name, Machine: m, Services: svcs,
		Placement: plan.Placement, CorePolicies: plan.Policies,
		HorizonUS: 6 * 3600 * 1_000_000, StartOffsetUS: 9 * 3600 * 1_000_000,
		WarmupFrac: 0.03, Seed: seed, NICRateAt: NICRate, Buckets: 72,
	}
}

// AnnualCost 由一次仿真能耗推算一年电费（元）。
// pricePerKWh：机房工业电价 元/度。
func AnnualCost(res *RunResult, pricePerKWh float64) float64 {
	kwhPerRun := res.EnergyJ / 3.6e6
	runsPerYear := 365.0 * 86400.0 / (float64(res.HorizonUS) / 1e6)
	return kwhPerRun * runsPerYear * pricePerKWh
}
