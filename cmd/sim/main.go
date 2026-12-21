package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"

	"miniso-yoyo-lottery/internal/inventory"
	"miniso-yoyo-lottery/internal/lottery"
	"miniso-yoyo-lottery/internal/member"
	"miniso-yoyo-lottery/internal/points"
	"miniso-yoyo-lottery/internal/reconcile"
)

type simResult struct {
	Strategy        string
	EffectiveDraws  int64
	RefusedDraws    int64
	DowngradedCount int64
	Issued          map[string]int64
	RemainingPoints int64
	FirstSoldOutAt  map[string]int64
	AllSoldOutAt    int64
	ReconcileOK     bool
	ChecksSummary   string
}

func runScenario(strategy string, seed int64) (simResult, error) {
	ctx := context.Background()
	tmpDir, err := os.MkdirTemp("", "yoyo-sim-"+strategy+"-*")
	if err != nil {
		return simResult{}, err
	}
	defer os.RemoveAll(tmpDir)

	memSvc, err := member.NewService(filepath.Join(tmpDir, "member.db"))
	if err != nil {
		return simResult{}, err
	}
	defer memSvc.Close()

	ptsSvc, err := points.NewService(filepath.Join(tmpDir, "points.db"))
	if err != nil {
		return simResult{}, err
	}
	defer ptsSvc.Close()

	invSvc, err := inventory.NewService(filepath.Join(tmpDir, "inventory.db"), lottery.DefaultInventoryItems())
	if err != nil {
		return simResult{}, err
	}
	defer invSvc.Close()

	lotSvc, err := lottery.NewService(filepath.Join(tmpDir, "lottery.db"), memSvc, ptsSvc, invSvc)
	if err != nil {
		return simResult{}, err
	}
	defer lotSvc.Close()

	rng := rand.New(rand.NewSource(seed))
	lotSvc.SetRandFunc(func(max int64) int64 { return rng.Int63n(max) })

	if err := lotSvc.SetStrategy(ctx, strategy); err != nil {
		return simResult{}, err
	}

	const memberCount = 200
	const drawsPerMember = 10
	memberIDs := make([]int64, 0, memberCount)
	for i := 1; i <= memberCount; i++ {
		m, _, err := lotSvc.Register(ctx, fmt.Sprintf("1380000%04d", i), fmt.Sprintf("测试会员%03d", i))
		if err != nil {
			return simResult{}, err
		}
		memberIDs = append(memberIDs, m.ID)
	}

	res := simResult{
		Strategy:       strategy,
		Issued:         make(map[string]int64),
		FirstSoldOutAt: make(map[string]int64),
	}

	var attempt int64
	for round := 0; round < drawsPerMember; round++ {
		for _, mid := range memberIDs {
			attempt++
			dr, err := lotSvc.Draw(ctx, mid)
			if errors.Is(err, lottery.ErrSoldOut) {
				res.RefusedDraws++
				continue
			}
			if err != nil {
				return simResult{}, err
			}
			res.EffectiveDraws++
			if dr.Order.Downgraded {
				res.DowngradedCount++
			}
			if dr.Order.IsPhysical {
				res.Issued[dr.Order.PrizeID]++
			}

			pool, _ := lotSvc.GetPoolStatus(ctx)
			for _, pv := range pool.Prizes {
				if pv.IsPhysical && pv.SoldOut {
					if _, seen := res.FirstSoldOutAt[pv.Tier]; !seen {
						res.FirstSoldOutAt[pv.Tier] = attempt
					}
				}
			}
			if pool.AllPhysicalSoldOut && res.AllSoldOutAt == 0 {
				res.AllSoldOutAt = attempt
			}
		}
	}

	rep, err := reconcile.Check(ctx, memSvc, ptsSvc, invSvc, lotSvc)
	if err != nil {
		return simResult{}, err
	}
	res.RemainingPoints = rep.PointsSummary.TotalBalance
	res.ReconcileOK = rep.OK
	for _, c := range rep.Checks {
		mark := "PASS"
		if !c.Pass {
			mark = "FAIL"
		}
		res.ChecksSummary += fmt.Sprintf("  - [%s] %s (%s)\n", mark, c.Name, c.Detail)
	}
	return res, nil
}

func runChiSquare(samples int64, seed int64) (float64, map[string]int64) {
	rng := rand.New(rand.NewSource(seed))
	prizes := lottery.DefaultPrizes()
	counts := make(map[string]int64)
	for i := int64(0); i < samples; i++ {
		p, err := lottery.PickPrize(prizes, rng.Int63n(lottery.TotalWeightBP))
		if err != nil {
			panic(err)
		}
		counts[p.PrizeID]++
	}
	var chi2 float64
	for _, p := range prizes {
		exp := float64(samples) * float64(p.WeightBP) / float64(lottery.TotalWeightBP)
		obs := float64(counts[p.PrizeID])
		chi2 += math.Pow(obs-exp, 2) / exp
	}
	return chi2, counts
}

func main() {
	fmt.Println("=== YOYO 积分抽奖仿真报告 (200人 × 10抽 = 2000次，固定随机种子 20261221) ===")
	fmt.Println()
	for _, st := range []string{lottery.StrategyB, lottery.StrategyA, lottery.StrategyC} {
		r, err := runScenario(st, 20261221)
		if err != nil {
			panic(err)
		}
		p1Rate := 0.0
		if r.EffectiveDraws > 0 {
			p1Rate = float64(r.Issued["p1"]) / float64(r.EffectiveDraws) * 100
		}
		fmt.Printf("【策略 %s】\n", r.Strategy)
		fmt.Printf("  有效扣分抽奖: %d 次 | 拒绝未扣分: %d 次 | 降级谢谢参与: %d 次 | 剩余积分总额: %d\n",
			r.EffectiveDraws, r.RefusedDraws, r.DowngradedCount, r.RemainingPoints)
		fmt.Printf("  实发奖品: 一等奖=%d (理论期望20), 二等奖=%d (理论期望100), 三等奖=%d (理论期望400)\n",
			r.Issued["p1"], r.Issued["p2"], r.Issued["p3"])
		fmt.Printf("  一等奖实际中奖率 (基于有效抽奖): %.4f%% (基准配置 1.0000%%)\n", p1Rate)
		fmt.Printf("  售罄节点(按尝试次数): 一等奖@%d, 二等奖@%d, 三等奖@%d, 全部实物售罄@%d\n",
			r.FirstSoldOutAt["一等奖"], r.FirstSoldOutAt["二等奖"], r.FirstSoldOutAt["三等奖"], r.AllSoldOutAt)
		fmt.Printf("  四方对账结果: %v\n%s\n", r.ReconcileOK, r.ChecksSummary)
	}

	const n = 100000
	chi2, counts := runChiSquare(n, 20261221)
	fmt.Printf("=== 4.4 无库存上限概率自动化验证 (N=%d) ===\n", n)
	fmt.Printf("  一等奖: %d (期望 1000, %.3f%%)\n", counts["p1"], float64(counts["p1"])/n*100)
	fmt.Printf("  二等奖: %d (期望 5000, %.3f%%)\n", counts["p2"], float64(counts["p2"])/n*100)
	fmt.Printf("  三等奖: %d (期望 20000, %.3f%%)\n", counts["p3"], float64(counts["p3"])/n*100)
	fmt.Printf("  谢谢参与: %d (期望 74000, %.3f%%)\n", counts["p4"], float64(counts["p4"])/n*100)
	fmt.Printf("  卡方统计量 χ² = %.4f (df=3, α=0.01 临界值 11.345) → PASS=%v\n", chi2, chi2 < 11.345)
}
