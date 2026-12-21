package lottery_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"miniso-yoyo-lottery/internal/inventory"
	"miniso-yoyo-lottery/internal/lottery"
	"miniso-yoyo-lottery/internal/member"
	"miniso-yoyo-lottery/internal/points"
	"miniso-yoyo-lottery/internal/reconcile"
)

type testEnv struct {
	mem *member.Service
	pts *points.Service
	inv *inventory.Service
	lot *lottery.Service
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	mem, err := member.NewService(filepath.Join(dir, "member.db"))
	if err != nil {
		t.Fatalf("member: %v", err)
	}
	pts, err := points.NewService(filepath.Join(dir, "points.db"))
	if err != nil {
		t.Fatalf("points: %v", err)
	}
	inv, err := inventory.NewService(filepath.Join(dir, "inventory.db"), lottery.DefaultInventoryItems())
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	lot, err := lottery.NewService(filepath.Join(dir, "lottery.db"), mem, pts, inv)
	if err != nil {
		t.Fatalf("lottery: %v", err)
	}
	t.Cleanup(func() {
		_ = lot.Close()
		_ = inv.Close()
		_ = pts.Close()
		_ = mem.Close()
	})
	return &testEnv{mem: mem, pts: pts, inv: inv, lot: lot}
}

func TestRegister_DuplicatePhoneNoDoubleGrant(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)

	m, bal, err := env.lot.Register(ctx, "13900001111", "YOYO粉")
	if err != nil {
		t.Fatalf("first register failed: %v", err)
	}
	if bal != 1000 {
		t.Fatalf("want balance 1000, got %d", bal)
	}

	_, _, err = env.lot.Register(ctx, "13900001111", "重复注册")
	if !errors.Is(err, member.ErrPhoneExists) {
		t.Fatalf("want ErrPhoneExists, got %v", err)
	}

	// Also verify points service rejects duplicate bizNo directly (idempotency).
	bal2, already, err := env.pts.Grant(ctx, m.ID, 1000, fmt.Sprintf("REG_%d", m.ID), points.TypeRegisterGrant, "dup")
	if err != nil || !already || bal2 != 1000 {
		t.Fatalf("expected idempotent grant, got bal=%d already=%v err=%v", bal2, already, err)
	}
}

func TestDraw_NoOversellUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	// Always roll 0 (1st prize).
	env.lot.SetRandFunc(func(max int64) int64 { return 0 })
	if err := env.lot.SetStrategy(ctx, lottery.StrategyA); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	var wonP1 atomic.Int64
	const workers = 30
	ids := make([]int64, workers)
	for i := 0; i < workers; i++ {
		m, _, err := env.lot.Register(ctx, fmt.Sprintf("1370000%04d", i), "U")
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = m.ID
	}

	for _, id := range ids {
		wg.Add(1)
		go func(mid int64) {
			defer wg.Done()
			res, err := env.lot.Draw(ctx, mid)
			if err != nil {
				t.Errorf("draw failed: %v", err)
				return
			}
			if res.Order.PrizeID == "p1" {
				wonP1.Add(1)
			}
		}(id)
	}
	wg.Wait()

	if wonP1.Load() != 3 {
		t.Fatalf("want exactly 3 first-prize wins (no oversell), got %d", wonP1.Load())
	}
	rep, err := reconcile.Check(ctx, env.mem, env.pts, env.inv, env.lot)
	if err != nil || !rep.OK {
		t.Fatalf("reconcile failed: err=%v ok=%v checks=%+v", err, rep.OK, rep.Checks)
	}
}

func TestDraw_FaultAutoRefund_R4(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	env.lot.SetRandFunc(func(max int64) int64 { return 0 }) // would win p1
	env.inv.SetInjectFault(true)

	m, _, err := env.lot.Register(ctx, "13900002222", "FaultUser")
	if err != nil {
		t.Fatal(err)
	}
	res, err := env.lot.Draw(ctx, m.ID)
	if err != nil {
		t.Fatalf("draw should compensate instead of returning raw error: %v", err)
	}
	if res.Order.Status != lottery.StatusFailedRefunded {
		t.Fatalf("want FAILED_REFUNDED, got %s", res.Order.Status)
	}
	if res.Balance != 1000 {
		t.Fatalf("want auto-refunded balance 1000, got %d", res.Balance)
	}
	rep, err := reconcile.Check(ctx, env.mem, env.pts, env.inv, env.lot)
	if err != nil || !rep.OK {
		t.Fatalf("reconcile failed: err=%v ok=%v checks=%+v", err, rep.OK, rep.Checks)
	}
}

func TestRefundOrder_ConcurrentOnceOnlyAndRestocks_R4(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	env.lot.SetRandFunc(func(max int64) int64 { return 0 }) // always p1

	m, _, err := env.lot.Register(ctx, "13900003333", "RefundUser")
	if err != nil {
		t.Fatal(err)
	}
	dr, err := env.lot.Draw(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dr.Order.PrizeID != "p1" || dr.Balance != 900 {
		t.Fatalf("unexpected draw result: %+v", dr)
	}

	var wg sync.WaitGroup
	var okCount atomic.Int64
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := env.lot.RefundOrder(ctx, m.ID, dr.Order.OrderNo); err == nil {
				okCount.Add(1)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 1 {
		t.Fatalf("expected exactly 1 refund success, got %d", okCount.Load())
	}
	bal, _ := env.pts.GetBalance(ctx, m.ID)
	if bal != 1000 {
		t.Fatalf("want balance restored to 1000, got %d", bal)
	}
	stocks, _ := env.inv.GetMap(ctx)
	if stocks["p1"].Stock != 3 {
		t.Fatalf("want p1 stock restored to 3, got %d", stocks["p1"].Stock)
	}
	rep, err := reconcile.Check(ctx, env.mem, env.pts, env.inv, env.lot)
	if err != nil || !rep.OK {
		t.Fatalf("reconcile failed: err=%v ok=%v checks=%+v", err, rep.OK, rep.Checks)
	}
}

func TestActivityStopAndResume(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t)
	m, _, err := env.lot.Register(ctx, "13900004444", "OpsUser")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.lot.SetActivityStatus(ctx, lottery.ActivityStopped); err != nil {
		t.Fatal(err)
	}
	if _, err := env.lot.Draw(ctx, m.ID); !errors.Is(err, lottery.ErrActivityStopped) {
		t.Fatalf("want ErrActivityStopped, got %v", err)
	}
	bal, _ := env.pts.GetBalance(ctx, m.ID)
	if bal != 1000 {
		t.Fatalf("stopped activity must not deduct points, got %d", bal)
	}
}

func TestProbabilityDistribution_ChiSquare(t *testing.T) {
	const samples = 100000
	rng := rand.New(rand.NewSource(42))
	prizes := lottery.DefaultPrizes()
	counts := make(map[string]int64)
	for i := 0; i < samples; i++ {
		p, err := lottery.PickPrize(prizes, rng.Int63n(lottery.TotalWeightBP))
		if err != nil {
			t.Fatal(err)
		}
		counts[p.PrizeID]++
	}
	var chi2 float64
	for _, p := range prizes {
		exp := float64(samples) * float64(p.WeightBP) / float64(lottery.TotalWeightBP)
		obs := float64(counts[p.PrizeID])
		chi2 += math.Pow(obs-exp, 2) / exp
	}
	// df = 3, alpha = 0.01 critical value = 11.345
	if chi2 >= 11.345 {
		t.Fatalf("chi-square goodness-of-fit failed: chi2=%.4f (counts=%+v)", chi2, counts)
	}
	t.Logf("chi-square PASS: chi2=%.4f (counts=%+v)", chi2, counts)
}
