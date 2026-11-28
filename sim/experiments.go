package sim

import "fmt"

// 电价（元/度）与机器数量假设，集中在一处便于调整。
const PricePerKWh = 0.8
const MachinesPerService = 10 // 每种服务假设部署 10 台同类机

// SweepPoint 负载扫描单点。
type SweepPoint struct {
	RatePerSec  float64   `json:"ratePerSec"`
	Utilization float64   `json:"utilization"`
	P50US       float64   `json:"p50us"`
	P99US       float64   `json:"p99us"`
	P999US      float64   `json:"p999us"`
	MeanUS      float64   `json:"meanus"`
	PowerW      float64   `json:"powerW"`
	Validation  Validation `json:"validation"`
}

// SweepResult 一条策略在整条负载曲线上的表现。
type SweepResult struct {
	PolicyName string       `json:"policyName"`
	Points     []SweepPoint `json:"points"`
}

// RunSweep 对一条策略跑完整负载扫描，同时保留解析估算对照。
func RunSweep(m *Machine, svc *Service, pol *Policy, seed uint64) SweepResult {
	out := SweepResult{PolicyName: pol.Name}
	for _, rate := range SweepRates() {
		cfg := SweepConfig(m, svc, pol, rate, seed)
		res := Run(cfg)
		v := ValidateAgainst(m, svc, pol, res, rate, 300)
		util := rate * svc.SvcMeanUS / 1e6 / float64(m.Cores)
		out.Points = append(out.Points, SweepPoint{
			RatePerSec: rate, Utilization: util,
			P50US: res.Latency.P50US, P99US: res.Latency.P99US, P999US: res.Latency.P999US,
			MeanUS: res.Latency.MeanUS, PowerW: res.PowerAvgW, Validation: v,
		})
	}
	return out
}

// PolicyComparison 任务 2：每种调法相对 eco 基线的延迟与电费变化。
type PolicyComparison struct {
	PolicyName     string  `json:"policyName"`
	Desc           string  `json:"desc"`
	P50US          float64 `json:"p50us"`
	P99US          float64 `json:"p99us"`
	MeanUS         float64 `json:"meanus"`
	AvgPowerW      float64 `json:"avgPowerW"`
	AnnualCostY    float64 `json:"annualCostY"`
	DeltaP99Pct    float64 `json:"deltaP99Pct"`
	DeltaCostY     float64 `json:"deltaCostY"`
	DeltaCostPct   float64 `json:"deltaCostPct"`
	Wakeups        int64   `json:"wakeups"`
	SpinUS         int64   `json:"spinUs"`
}

// RunPolicyComparison 在低负载（午休场景）下对比全部策略。
func RunPolicyComparison(m *Machine, svc *Service, seed uint64) ([]PolicyComparison, *RunResult) {
	pols := []*Policy{PolicyEco(), PolicyCapC6(), PolicyCapC1(), PolicyBalanced(), PolicyFixedTop(), PolicySpin()}
	var baseCost float64
	var baseP99 float64
	out := make([]PolicyComparison, 0, len(pols))
	var baseResult *RunResult
	for i, pol := range pols {
		cfg := FocusConfig(m, svc, pol, seed+uint64(i))
		res := Run(cfg)
		cost := AnnualCost(res, PricePerKWh)
		var wakes int64
		for _, c := range res.CoresOut {
			wakes += c.Wakeups
		}
		var spin int64
		for _, c := range res.CoresOut {
			spin += c.SpinUS
		}
		if i == 0 {
			baseCost, baseP99, baseResult = cost, res.Latency.P99US, res
		}
		cmp := PolicyComparison{
			PolicyName: pol.Name, Desc: PolicyDesc(pol.Name),
			P50US: res.Latency.P50US, P99US: res.Latency.P99US, MeanUS: res.Latency.MeanUS,
			AvgPowerW: res.PowerAvgW, AnnualCostY: cost,
			DeltaCostY: (cost - baseCost) * MachinesPerService,
			Wakeups: wakes, SpinUS: spin,
		}
		if baseP99 > 0 {
			cmp.DeltaP99Pct = (res.Latency.P99US - baseP99) / baseP99 * 100
		}
		if baseCost > 0 {
			cmp.DeltaCostPct = (cost - baseCost) / baseCost * 100
		}
		out = append(out, cmp)
	}
	return out, baseResult
}

// PolicyDesc 策略的人话说明。
func PolicyDesc(name string) string {
	switch name {
	case "eco":
		return "厂家默认：允许 C10 深睡 + ondemand 调频"
	case "cap-c6":
		return "限深 C6：禁 C10，唤醒 ≤90us"
	case "cap-c1":
		return "限浅睡 C1：唤醒 ≤2us，基本无感"
	case "balanced":
		return "限 C3：唤醒 25us，功耗与延迟折中"
	case "fixed-top":
		return "锁最高频 2.8GHz，不限制休眠"
	case "spin":
		return "忙等保活：常驻 C0 + 最高频，零唤醒代价"
	default:
		return name
	}
}

// ColoComparison 任务 3：混部方案对比。
type ColoComparison struct {
	PlanName       string  `json:"planName"`
	Desc           string  `json:"desc"`
	MatchP99US     float64 `json:"matchP99us"`
	ClearP99US     float64 `json:"clearP99us"`
	MatchMeanUS    float64 `json:"matchMeanus"`
	AvgPowerW      float64 `json:"avgPowerW"`
	AnnualCostY    float64 `json:"annualCostY"`
	PassSLO        bool    `json:"passSlo"`
}

// RunColoComparison 枚举全部混部方案并跑全天窗口。
func RunColoComparison(m *Machine, match, clear *Service, seed uint64) ([]ColoComparison, map[string]*RunResult) {
	plans := ColoPlans(m, match, clear)
	svcs := []*Service{match, clear}
	out := make([]ColoComparison, 0, len(plans))
	raw := map[string]*RunResult{}
	for i, plan := range plans {
		cfg := ColoRunConfigWindow(m, svcs, plan, seed+uint64(i))
		res := Run(cfg)
		raw[plan.Name] = res
		c := ColoComparison{
			PlanName: plan.Name, Desc: plan.Desc,
			MatchP99US:  res.PerService[0].P99US,
			ClearP99US:  res.PerService[1].P99US,
			MatchMeanUS: res.PerService[0].MeanUS,
			AvgPowerW:   res.PowerAvgW,
			AnnualCostY: AnnualCost(res, PricePerKWh),
			PassSLO:     int64(res.PerService[0].P99US) <= match.SLOP99US,
		}
		out = append(out, c)
	}
	return out, raw
}

// FleetGateSummary 任务 4：批量策略生成 + 过闸汇总。
type FleetGateSummary struct {
	Reports    []GateReport `json:"reports"`
	TotalCostY float64      `json:"totalCostY"`
	PassedAll  bool         `json:"passedAll"`
	MaxRounds  int          `json:"maxRounds"`
}

// RunFleetGate 对整个机房清单批量生成策略并过闸。
// 默认窗口 11:00–12:00：前半段盘中高负载、后半段进入午休深睡，两种工况都覆盖。
func RunFleetGate(specs []FleetSpec, seed uint64, startHour, hours float64) FleetGateSummary {
	if hours <= 0 {
		startHour, hours = 11, 1
	}
	ms := Machines()
	svcs := Services()
	targets := DefaultGateTargets(ms)
	sum := FleetGateSummary{PassedAll: true}
	for _, spec := range specs {
		rep := RunGateWindow(spec, ms, svcs, targets, PricePerKWh, seed, startHour, hours)
		sum.Reports = append(sum.Reports, rep)
		sum.TotalCostY += rep.AnnualCostY
		if !rep.Passed {
			sum.PassedAll = false
		}
		if rep.Rounds > sum.MaxRounds {
			sum.MaxRounds = rep.Rounds
		}
	}
	return sum
}

// FocusTimeline 任务 1 焦点窗口：逐核时间线 + 逐请求 + 分桶曲线。
type FocusTimeline struct {
	EcoResult  *RunResult `json:"ecoResult"`
	SpinResult *RunResult `json:"spinResult"`
	LowRate    float64    `json:"lowRate"`
	HighRate   float64    `json:"highRate"`
}

// RunFocusTimeline 跑午休低负载焦点窗口（eco vs spin 对照）。
func RunFocusTimeline(m *Machine, svc *Service, seed uint64) FocusTimeline {
	low := svc.RateAt(13 * 3600)
	high := svc.RateAt(10 * 3600)
	return FocusTimeline{
		EcoResult:  Run(FocusConfig(m, svc, PolicyEco(), seed)),
		SpinResult: Run(FocusConfig(m, svc, PolicySpin(), seed+1)),
		LowRate:    low, HighRate: high,
	}
}

// DailyCurve 任务 1：一整天随交易节奏变化的延迟与功耗曲线。
type DailyCurve struct {
	Result *RunResult `json:"result"`
}

// RunDailyCurve 跑全天（或窗口）曲线。
func RunDailyCurve(m *Machine, svcs []*Service, pol *Policy, seed uint64, startHour, hours float64) *RunResult {
	cfg := WindowConfig("curve", m, svcs, pol, startHour, hours, seed)
	return Run(cfg)
}

// CheckReport 把一次仿真的全部自检整理成可展示文本。
func CheckReport(res *RunResult) string {
	s := ""
	for _, c := range res.Checks {
		mark := "PASS"
		if !c.Pass {
			mark = "FAIL"
		}
		s += fmt.Sprintf("  [%s] %s %s\n", mark, c.Name, c.Detail)
	}
	return s
}
