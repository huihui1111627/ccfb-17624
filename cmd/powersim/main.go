package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"powersim/sim"
)

func main() {
	outDir := flag.String("out", "web/data", "JSON 输出目录")
	seed := flag.Uint64("seed", 20261129, "随机种子")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fail(err)
	}
	ms := sim.Machines()
	svcs := sim.Services()
	m8, m16, m32 := ms["aurora-8"], ms["borealis-16"], ms["cygnus-32"]
	match, clearing := svcs[0], svcs[2]
	_ = svcs[1] // marketdata 由 catalog 与 fleet 实验使用

	t0 := time.Now()
	step := func(name string, fn func() any) {
		s := time.Now()
		v := fn()
		writeJSON(filepath.Join(*outDir, name+".json"), v)
		fmt.Printf("[%6.1fs] %s\n", time.Since(s).Seconds(), name)
	}

	// 静态目录
	writeJSON(filepath.Join(*outDir, "catalog.json"), sim.BuildCatalog())

	// 任务 1：负载扫描（eco vs spin），低负载翘尾
	step("sweep-matching-eco", func() any {
		return sim.RunSweep(m8, match, sim.PolicyEco(), *seed)
	})
	step("sweep-matching-spin", func() any {
		return sim.RunSweep(m8, match, sim.PolicySpin(), *seed)
	})
	step("sweep-matching-balanced", func() any {
		return sim.RunSweep(m8, match, sim.PolicyBalanced(), *seed)
	})

	// 任务 1：午休焦点窗口（逐核时间线 + 逐请求）
	step("focus-matching", func() any {
		return sim.RunFocusTimeline(m8, match, *seed)
	})

	// 任务 1：全天曲线（9:00-15:00 窗口，覆盖开盘/午休/午后）
	step("daily-curve-eco", func() any {
		return sim.RunDailyCurve(m16, svcs, sim.PolicyEco(), *seed, 9, 6)
	})
	step("daily-curve-spin", func() any {
		return sim.RunDailyCurve(m16, svcs, sim.PolicySpin(), *seed, 9, 6)
	})

	// 任务 2：策略对比（低负载下各调法的延迟与电费）
	step("policy-comparison", func() any {
		cmp, _ := sim.RunPolicyComparison(m8, match, *seed)
		return cmp
	})

	// 任务 3：混部方案枚举
	step("colo-comparison", func() any {
		out, _ := sim.RunColoComparison(m16, match, clearing, *seed)
		return out
	})

	// 任务 4：机房批量策略生成 + 过闸（11:00-12:00 短窗口覆盖盘中与午休入睡）
	step("fleet-gate", func() any {
		return sim.RunFleetGate(sim.FleetInventory(), *seed, 0, 0)
	})

	// 大机型全天曲线（cygnus 清算）
	step("daily-curve-clearing", func() any {
		return sim.RunDailyCurve(m32, []*sim.Service{clearing}, sim.PolicyEco(), *seed, 14, 6)
	})

	fmt.Printf("全部实验完成，总耗时 %.1fs，输出目录 %s\n", time.Since(t0).Seconds(), *outDir)
}

func writeJSON(path string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
