package sim

import "fmt"

// FleetSpec 机房里一台机器及其跑的服务（用服务名引用）。
type FleetSpec struct {
	ID        string         `json:"id"`
	Machine   string         `json:"machine"`
	Services  []string       `json:"services"`
	Dedicated map[string]int `json:"dedicated"`
}

// GateTarget 下发前必须满足的目标。
type GateTarget struct {
	P99USBySvc map[string]int64 // 每个服务的 p99 上限
	MaxPowerW  map[string]float64
	MaxAnnualY map[string]float64 // 可选：年电费上限（元）
}

// GateReport 单台机器的 gate 结果。
type GateReport struct {
	Spec          FleetSpec  `json:"spec"`
	Passed        bool       `json:"passed"`
	Rounds        int        `json:"rounds"`
	PolicyByCore  []string   `json:"policyByCore"`
	Result        *RunResult `json:"result"`
	Violations    []string   `json:"violations"`
	AnnualCostY   float64    `json:"annualCostY"`
}

// FleetInventory 造一个典型机房：撮合/行情/清算各若干台，外加混部机。
func FleetInventory() []FleetSpec {
	return []FleetSpec{
		{ID: "match-01", Machine: "aurora-8", Services: []string{"matching"}, Dedicated: map[string]int{"matching": 8}},
		{ID: "match-02", Machine: "aurora-8", Services: []string{"matching"}, Dedicated: map[string]int{"matching": 8}},
		{ID: "md-01", Machine: "aurora-8", Services: []string{"marketdata"}, Dedicated: map[string]int{"marketdata": 8}},
		{ID: "mix-01", Machine: "borealis-16", Services: []string{"matching", "clearing"},
			Dedicated: map[string]int{"matching": 10, "clearing": 6}},
		{ID: "mix-02", Machine: "borealis-16", Services: []string{"marketdata", "clearing"},
			Dedicated: map[string]int{"marketdata": 10, "clearing": 6}},
		{ID: "clear-01", Machine: "cygnus-32", Services: []string{"clearing"}, Dedicated: map[string]int{"clearing": 32}},
		{ID: "clear-02", Machine: "cygnus-32", Services: []string{"clearing"}, Dedicated: map[string]int{"clearing": 32}},
	}
}

// FleetInventorySmall 是测试用的精简清单：每种机型/服务组合各一台。
func FleetInventorySmall() []FleetSpec {
	return []FleetSpec{
		{ID: "match-01", Machine: "aurora-8", Services: []string{"matching"}, Dedicated: map[string]int{"matching": 8}},
		{ID: "md-01", Machine: "aurora-8", Services: []string{"marketdata"}, Dedicated: map[string]int{"marketdata": 8}},
		{ID: "mix-01", Machine: "borealis-16", Services: []string{"matching", "clearing"},
			Dedicated: map[string]int{"matching": 10, "clearing": 6}},
		{ID: "clear-01", Machine: "cygnus-32", Services: []string{"clearing"}, Dedicated: map[string]int{"clearing": 32}},
	}
}

// DefaultGateTargets 按服务 SLO 与机器型号功耗上限生成目标。
func DefaultGateTargets(machines map[string]*Machine) GateTarget {
	t := GateTarget{P99USBySvc: map[string]int64{}, MaxPowerW: map[string]float64{}, MaxAnnualY: map[string]float64{}}
	for _, s := range Services() {
		t.P99USBySvc[s.Name] = s.SLOP99US
	}
	for name, m := range machines {
		// 铭牌功耗上限：固定 + 所有核 C0 满载最高频（任何合法策略都不应超过）
		peak := m.BasePowerW + float64(m.Cores)*(m.CStates[0].PowerW+m.Freqs[len(m.Freqs)-1].DynPowerW)
		t.MaxPowerW[name] = peak
	}
	return t
}

// escalation 是单条服务核策略的升级阶梯：省电 → 强响应。
func escalation(level int) *Policy {
	switch level {
	case 0:
		return PolicyEco()
	case 1:
		return PolicyBalanced()
	case 2:
		return PolicyCapC1()
	case 3:
		return PolicyFixedTop()
	default:
		return PolicySpin()
	}
}

// GeneratePolicies 按服务类型批量生成初始电源策略（规则驱动）。
// 延迟敏感服务的核给 balanced（限 C3，唤醒 25us），其余核 eco。
func GeneratePolicies(m *Machine, spec FleetSpec, allSvcs []*Service, levelBySvc map[string]int) []*Policy {
	pols := make([]*Policy, m.Cores)
	for i := range pols {
		pols[i] = PolicyEco().Clone()
	}
	cursor := 0
	for _, name := range spec.Services {
		svc := findService(allSvcs, name)
		n := m.Cores
		if spec.Dedicated != nil && spec.Dedicated[name] > 0 {
			n = spec.Dedicated[name]
		}
		level := 0
		if l, ok := levelBySvc[name]; ok {
			level = l
		} else if svc != nil && svc.Sensitive {
			level = 1
		}
		p := escalation(level)
		for i := cursor; i < cursor+n && i < m.Cores; i++ {
			pols[i] = p.Clone()
		}
		cursor += n
	}
	return pols
}

func placementFor(spec FleetSpec, m *Machine, nSvc int) [][]int {
	place := make([][]int, nSvc)
	if spec.Dedicated == nil {
		for i := range place {
			place[i] = allCores(m)
		}
		return place
	}
	cursor := 0
	idx := map[string]int{}
	for i, name := range spec.Services {
		idx[name] = i
		n := spec.Dedicated[name]
		place[i] = seq(cursor, cursor+n)
		cursor += n
	}
	return place
}

// RunGate 对一台机器生成策略并在仿真里过闸；不达标自动升级，最多 3 轮（全天）。
func RunGate(spec FleetSpec, machines map[string]*Machine, allSvcs []*Service, target GateTarget, pricePerKWh float64, seed uint64) GateReport {
	return RunGateWindow(spec, machines, allSvcs, target, pricePerKWh, seed, 0, 24)
}

// RunGateWindow 窗口版：startHour 起 hours 小时，速率按一天中的真实时刻求值。
func RunGateWindow(spec FleetSpec, machines map[string]*Machine, allSvcs []*Service, target GateTarget, pricePerKWh float64, seed uint64, startHour, hours float64) GateReport {
	m := machines[spec.Machine]
	svcs := make([]*Service, 0, len(spec.Services))
	for _, name := range spec.Services {
		svcs = append(svcs, findService(allSvcs, name))
	}
	levelBySvc := map[string]int{}
	for _, s := range svcs {
		if s.Sensitive {
			levelBySvc[s.Name] = 1
		} else {
			levelBySvc[s.Name] = 0
		}
	}

	var rep GateReport
	rep.Spec = spec
	for round := 0; round <= 3; round++ {
		rep.Rounds = round + 1
		pols := GeneratePolicies(m, spec, allSvcs, levelBySvc)
		cfg := &RunConfig{
			Tag: "gate-" + spec.ID, Machine: m, Services: svcs,
			Placement: placementFor(spec, m, len(svcs)), CorePolicies: pols,
			HorizonUS:     int64(hours * 3600 * 1_000_000),
			StartOffsetUS: int64(startHour * 3600 * 1_000_000),
			WarmupFrac:    0.03, Seed: seed + uint64(round*7),
			NICRateAt: NICRate, Buckets: int(hours * 12),
		}
		res := Run(cfg)
		rep.Result = res
		rep.PolicyByCore = make([]string, m.Cores)
		for i, p := range pols {
			rep.PolicyByCore[i] = p.Name
		}
		rep.AnnualCostY = AnnualCost(res, pricePerKWh)

		var violations []string
		for i, s := range svcs {
			limit := target.P99USBySvc[s.Name]
			if got := int64(res.PerService[i].P99US); got > limit {
				violations = append(violations, fmt.Sprintf("%s p99=%dus 超过 SLO %dus", s.Name, got, limit))
			}
		}
		if cap, ok := target.MaxPowerW[m.Name]; ok && res.PowerPeakW > cap {
			violations = append(violations, fmt.Sprintf("峰值功耗 %.1fW 超过上限 %.1fW", res.PowerPeakW, cap))
		}
		if cap, ok := target.MaxAnnualY[spec.ID]; ok && rep.AnnualCostY > cap {
			violations = append(violations, fmt.Sprintf("年电费 %.0f 元超过上限 %.0f 元", rep.AnnualCostY, cap))
		}
		rep.Violations = violations
		if len(violations) == 0 {
			rep.Passed = true
			return rep
		}
		// 只升级敏感服务的档位；不敏感服务不动（清算 SLO 宽松）
		for _, s := range svcs {
			if s.Sensitive && levelBySvc[s.Name] < 4 {
				levelBySvc[s.Name]++
			}
		}
	}
	rep.Passed = false
	return rep
}
