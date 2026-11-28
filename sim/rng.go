package sim

import "math"

// RNG 是确定性的 splitmix64 + 派生分布，保证同种子可复现。
type RNG struct {
	s         uint64
	nCache    float64
	hasNCache bool
}

func NewRNG(seed uint64) *RNG { return &RNG{s: seed} }

func (r *RNG) Uint64() uint64 {
	r.s += 0x9e3779b97f4a7c15
	z := r.s
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// Float64 返回 [0,1)
func (r *RNG) Float64() float64 {
	return float64(r.Uint64()>>11) / float64(uint64(1)<<53)
}

// Exp 返回均值 mean 的指数分布抽样。
func (r *RNG) Exp(mean float64) float64 {
	u := 1.0 - r.Float64()
	return -math.Log(u) * mean
}

// Poisson 返回泊松到达数（Knuth，小 λ 场景足够）。
func (r *RNG) Poisson(lambda float64) int {
	if lambda <= 0 {
		return 0
	}
	if lambda > 50 {
		// 大 λ 用正态近似后取整
		v := math.Round(lambda + math.Sqrt(lambda)*r.normal())
		if v < 0 {
			v = 0
		}
		return int(v)
	}
	l := math.Exp(-lambda)
	k := 0
	p := 1.0
	for {
		k++
		p *= r.Float64()
		if p <= l {
			return k - 1
		}
	}
}

// normal 标准正态（Box-Muller），缓存一个备用值。
func (r *RNG) normal() float64 {
	if r.hasNCache {
		r.hasNCache = false
		return r.nCache
	}
	u1 := 1.0 - r.Float64()
	u2 := 1.0 - r.Float64()
	rad := math.Sqrt(-2 * math.Log(u1))
	z0 := rad * math.Cos(2 * math.Pi * u2)
	r.nCache = rad * math.Sin(2 * math.Pi * u2)
	r.hasNCache = true
	return z0
}

// Lognormal 对数正态：给定算术均值与变异系数。
func (r *RNG) Lognormal(mean, cv float64) float64 {
	v := cv * cv
	sigma := math.Sqrt(math.Log(1 + v))
	mu := math.Log(mean) - sigma*sigma/2
	x := math.Exp(mu + sigma*r.normal())
	if x < 0.5 {
		x = 0.5
	}
	return x
}
