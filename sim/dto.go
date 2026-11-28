package sim

// CatalogDTO 是给前端的纯数据目录（去掉函数字段）。
type CatalogDTO struct {
	Machines   []MachineDTO   `json:"machines"`
	Services   []ServiceDTO   `json:"services"`
	Policies   []*Policy      `json:"policies"`
	SweepRates []float64      `json:"sweepRates"`
	PriceKWh   float64        `json:"pricePerKWh"`
}

type MachineDTO struct {
	Name       string      `json:"name"`
	Cores      int         `json:"cores"`
	BasePowerW float64     `json:"basePowerW"`
	Freqs      []FreqLevel `json:"freqs"`
	CStates    []CStateDef `json:"cstates"`
}

type ServiceDTO struct {
	Name      string  `json:"name"`
	SvcMeanUS float64 `json:"svcMeanUS"`
	SvcCV     float64 `json:"svcCV"`
	SLOP99US  int64   `json:"sloP99us"`
	Sensitive bool    `json:"sensitive"`
	Color     string  `json:"color"`
	PeakRate  float64 `json:"peakRate"`
}

// BuildCatalog 组装可序列化的目录。
func BuildCatalog() CatalogDTO {
	dto := CatalogDTO{Policies: make([]*Policy, 0), SweepRates: SweepRates(), PriceKWh: PricePerKWh}
	for _, m := range Machines() {
		dto.Machines = append(dto.Machines, MachineDTO{
			Name: m.Name, Cores: m.Cores, BasePowerW: m.BasePowerW,
			Freqs: m.Freqs, CStates: m.CStates,
		})
	}
	for _, s := range Services() {
		// 峰值速率：交易类取 10:00 附近，清算类取 17:00
		peak := s.RateAt(10 * 3600)
		if v := s.RateAt(17 * 3600); v > peak {
			peak = v
		}
		dto.Services = append(dto.Services, ServiceDTO{
			Name: s.Name, SvcMeanUS: s.SvcMeanUS, SvcCV: s.SvcCV,
			SLOP99US: s.SLOP99US, Sensitive: s.Sensitive, Color: s.Color, PeakRate: peak,
		})
	}
	for _, p := range AllPolicies() {
		dto.Policies = append(dto.Policies, p)
	}
	return dto
}
