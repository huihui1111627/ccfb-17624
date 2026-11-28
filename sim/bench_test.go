package sim

import "testing"

// BenchmarkWindow6h 衡量 16 核 6 小时窗口（数百万请求）的端到端仿真吞吐。
// 运行：go test ./sim/ -bench BenchmarkWindow6h -benchmem
func BenchmarkWindow6h(b *testing.B) {
	ms := Machines()
	svcs := ScaledServices(Services(), 0.04)
	cfg := WindowConfig("bench", ms["borealis-16"], svcs, PolicyEco(), 9, 6, 99)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := Run(cfg)
		if res.Latency.Count == 0 {
			b.Fatal("无延迟样本")
		}
	}
}
