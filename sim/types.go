package sim

// CStateDef 描述一个 C-state（休眠深度档）。
// index 0 固定为 C0（运行态，可忙可短暂空闲），数值越大睡得越深。
type CStateDef struct {
	Name       string  // 档名 C0/C1/C3/C6/C10
	EnterAfter int64   // 空闲多少 us 后允许进入该档
	WakeupUS   int64   // 从该档唤醒的延迟 us
	PowerW     float64 // 处于该档时每核功耗 W（C0 为活跃空载功耗）
}

// FreqLevel 描述一个 P-state（频率档）。
type FreqLevel struct {
	FreqMHz  float64
	DynPowerW float64 // 该频率下满载动态功耗 W（忙或忙等时叠加在 C0 空载之上）
}

// Perf 返回相对最高频的算力比例。
func (f FreqLevel) Perf(maxMHz float64) float64 {
	return f.FreqMHz / maxMHz
}

// Policy 是单核电源策略（混部时每个核可以给不同策略）。
type Policy struct {
	Name       string
	MaxCState  int     // 允许进入的最深 C-state 下标（0=不许睡，1=只能 C1 ...）
	Governor   string  // "ondemand" 或 "fixed"
	FixedMHz   float64 // governor=fixed 时的固定频率，0 表示用最高频
	Spin       bool    // 忙等保活：永不进休眠，常驻 C0 并拉满频率
	UpStep     int     // 每次 tick 向目标频率爬升的档数
	DownStep   int     // 每次 tick 降频档数
	TickUS     int64   // 频率调整 tick 间隔 us
	DownUtil   float64 // 利用率 EWMA 低于该值时降一档
}

// Machine 一台物理机的电源模型。
type Machine struct {
	Name     string
	Cores    int
	BasePowerW float64 // 封装/内存/风扇等固定功耗 W
	Freqs    []FreqLevel
	CStates  []CStateDef
}

func (m *Machine) MaxMHz() float64 { return m.Freqs[len(m.Freqs)-1].FreqMHz }

// Service 一类服务。SvcMeanUS 是最高频下的处理耗时（对数正态）。
type Service struct {
	Name       string
	SvcMeanUS  float64
	SvcCV      float64
	SLOP99US   int64   // p99 延迟目标 us
	Sensitive  bool    // 是否延迟敏感
	Dispatcher string  // "spread"（摊开，省电但易踩休眠）或 "pack"（优先唤醒核）
	Color      string
	// RateAt 返回一天内 tSec 秒时刻的请求到达率（次/秒）
	RateAt func(tSec float64) float64
}

// Request 单个请求，输入与逐请求输出都落在这一个结构上。
type Request struct {
	ID        int64 `json:"id"`
	ServiceID int   `json:"serviceId"`
	ArrivalUS int64 `json:"arrivalUs"`
	SvcUS     int64 `json:"svcUs"`
	Core      int   `json:"core"`
	StartUS   int64 `json:"startUs"`
	EndUS     int64 `json:"endUs"`
	WakeUS    int64 `json:"wakeUs"`
	QueueUS   int64 `json:"queueUs"`
	CompGen   int64 `json:"-"` // 完成事件代次：频率重排后旧事件作废
}

func (r *Request) LatencyUS() int64 { return r.EndUS - r.ArrivalUS }

// Segment 核状态时间线上的一段（仅焦点仿真保留原始分段）。
type Segment struct {
	StartUS int64 `json:"startUs"`
	EndUS   int64 `json:"endUs"`
	C       int   `json:"c"`
	FreqIdx int   `json:"freqIdx"`
	Busy    bool  `json:"busy"`
	Spin    bool  `json:"spin"`
}

// RunConfig 一次仿真的全部输入。
type RunConfig struct {
	Tag            string
	Machine        *Machine
	Services       []*Service
	Placement      [][]int    // 每个服务允许落在哪些核
	CorePolicies   []*Policy  // 每个核一条策略
	HorizonUS      int64
	StartOffsetUS  int64      // 仿真 t=0 对应一天中的时刻（速率曲线按此求值）
	WarmupFrac     float64
	Seed           uint64
	NICRateAt      func(tSec float64) float64 // 网卡中断到达率（次/秒）
	RecordTimeline bool
	RecordRequests bool
	Buckets        int // 时序分桶数（曲线用）
}

// LatencyStats 延迟统计；分位数优先用原始逐请求延迟精确计算。
type LatencyStats struct {
	Count      int     `json:"count"`
	MeanUS     float64 `json:"meanUs"`
	P50US      float64 `json:"p50us"`
	P90US      float64 `json:"p90us"`
	P95US      float64 `json:"p95us"`
	P99US      float64 `json:"p99us"`
	P999US     float64 `json:"p999us"`
	MaxUS      int64   `json:"maxUs"`
	HistEdges  []float64 `json:"histEdges"`
	HistCounts []int64   `json:"histCounts"`
}

type CoreResult struct {
	ID           int     `json:"id"`
	Policy       string  `json:"policy"`
	BusyUS       int64   `json:"busyUs"`
	SpinUS       int64   `json:"spinUs"`
	CStateTimeUS []int64 `json:"cstateTimeUs"`
	Wakeups      int64   `json:"wakeups"`
	NICWakeups   int64   `json:"nicWakeups"`
	EnergyJ      float64 `json:"energyJ"`
	AvgPowerW    float64 `json:"avgPowerW"`
}

type Bucket struct {
	TStartUS   int64   `json:"tStartUs"`
	TEndUS     int64   `json:"tEndUs"`
	Arrivals   int64   `json:"arrivals"`
	AvgPowerW  float64 `json:"avgPowerW"`
	AvgLatUS   float64 `json:"avgLatUs"`
	P99US      float64 `json:"p99us"`
}

type SelfCheck struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail"`
}

type RunResult struct {
	Tag        string      `json:"tag"`
	Machine    string      `json:"machine"`
	Cores      int         `json:"cores"`
	HorizonUS  int64       `json:"horizonUs"`
	WarmupUS   int64       `json:"warmupUs"`
	ReqTotal   int64       `json:"reqTotal"`
	NICTotal   int64       `json:"nicTotal"`
	Latency    LatencyStats `json:"latency"`
	PerService []LatencyStats `json:"perService"`
	PowerAvgW  float64     `json:"powerAvgW"`
	PowerPeakW float64     `json:"powerPeakW"`
	EnergyJ    float64     `json:"energyJ"`
	CoresOut   []CoreResult `json:"coresOut"`
	Buckets    []Bucket     `json:"buckets"`
	Segments   [][]Segment  `json:"segments"`
	Requests   []Request    `json:"requests"`
	Checks     []SelfCheck  `json:"checks"`
}
