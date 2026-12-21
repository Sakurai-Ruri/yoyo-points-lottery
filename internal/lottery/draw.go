package lottery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"miniso-yoyo-lottery/internal/inventory"
	"miniso-yoyo-lottery/internal/points"
)

// PickPrize selects a prize using exact integer basis-point weights (zero float64 math).
// r must be in [0, sum(WeightBP)).
func PickPrize(candidates []PrizeConfig, r int64) (PrizeConfig, error) {
	if len(candidates) == 0 {
		return PrizeConfig{}, errors.New("no prize candidates")
	}
	var total int64
	for _, c := range candidates {
		total += c.WeightBP
	}
	if total <= 0 {
		return PrizeConfig{}, errors.New("total weight must be positive")
	}
	if r < 0 || r >= total {
		return PrizeConfig{}, fmt.Errorf("roll %d out of range [0,%d)", r, total)
	}
	var acc int64
	for _, c := range candidates {
		acc += c.WeightBP
		if r < acc {
			return c, nil
		}
	}
	return candidates[len(candidates)-1], nil
}

// Draw executes one lottery draw across isolated points, inventory, and lottery services.
func (s *Service) Draw(ctx context.Context, memberID int64) (DrawResult, error) {
	if _, err := s.member.GetByID(ctx, memberID); err != nil {
		return DrawResult{}, err
	}
	strategy, actStatus, drawCost, err := s.getConfig(ctx)
	if err != nil {
		return DrawResult{}, err
	}
	if actStatus != ActivityOpen {
		return DrawResult{}, ErrActivityStopped
	}
	cfgs, err := s.listPrizeConfigs(ctx)
	if err != nil {
		return DrawResult{}, err
	}
	thanks := findThanks(cfgs)

	// Strategy C: pre-check before deducting points so zero points are taken when sold out.
	var preRolled PrizeConfig
	if strategy == StrategyC {
		preRolled, err = s.preCheckStrategyC(ctx, cfgs)
		if err != nil {
			return DrawResult{}, err
		}
	}

	orderNo := "ORD" + uuid.New().String()[:12]
	now := time.Now().UTC()

	// Step 1: Deduct points in points.db (committed independently).
	bal, _, err := s.points.Deduct(ctx, memberID, drawCost, "DRAW_"+orderNo, "积分兑换盲盒抽奖")
	if err != nil {
		return DrawResult{}, err
	}

	// Step 2: Execute strategy + inventory deduction (compensate via points.Refund on fault).
	picked, downgraded, note, err := s.resolvePrize(ctx, strategy, orderNo, cfgs, thanks, preRolled)
	if err != nil {
		return s.compensate(ctx, memberID, orderNo, drawCost, strategy, now, err.Error())
	}

	status := StatusThanks
	if picked.IsPhysical {
		status = StatusWonUnshipped
	}
	ord := DrawOrder{
		OrderNo: orderNo, MemberID: memberID, PrizeID: picked.PrizeID, PrizeName: picked.Name,
		Tier: picked.Tier, IsPhysical: picked.IsPhysical, CostPoints: drawCost,
		Status: status, Strategy: strategy, Downgraded: downgraded, CreatedAt: now,
	}
	if err := s.insertOrder(ctx, ord); err != nil {
		return DrawResult{}, err
	}
	return DrawResult{Order: ord, Balance: bal, Note: note}, nil
}

func (s *Service) preCheckStrategyC(ctx context.Context, cfgs []PrizeConfig) (PrizeConfig, error) {
	stocks, err := s.inv.GetMap(ctx)
	if err != nil {
		return PrizeConfig{}, err
	}
	var physRem int64
	for _, c := range cfgs {
		if c.IsPhysical && stocks[c.PrizeID].Stock > 0 {
			physRem += stocks[c.PrizeID].Stock
		}
	}
	if physRem == 0 {
		return PrizeConfig{}, ErrSoldOut
	}
	picked, err := PickPrize(cfgs, s.roll(TotalWeightBP))
	if err != nil {
		return PrizeConfig{}, err
	}
	if picked.IsPhysical && stocks[picked.PrizeID].Stock <= 0 {
		return PrizeConfig{}, ErrSoldOut
	}
	return picked, nil
}

func (s *Service) resolvePrize(ctx context.Context, strategy, orderNo string, cfgs []PrizeConfig, thanks, preRolled PrizeConfig) (PrizeConfig, bool, string, error) {
	switch strategy {
	case StrategyA:
		picked, err := PickPrize(cfgs, s.roll(TotalWeightBP))
		if err != nil {
			return PrizeConfig{}, false, "", err
		}
		if !picked.IsPhysical {
			return picked, false, "", nil
		}
		_, _, err = s.inv.Deduct(ctx, picked.PrizeID, "DEDUCT_"+orderNo, "抽奖中奖扣减")
		if errors.Is(err, inventory.ErrOutOfStock) {
			return thanks, true, "抽中奖品库存已空，按策略A降级为谢谢参与", nil
		}
		return picked, false, "", err

	case StrategyB:
		excluded := make(map[string]bool)
		for attempt := 0; attempt < 5; attempt++ {
			stocks, err := s.inv.GetMap(ctx)
			if err != nil {
				return PrizeConfig{}, false, "", err
			}
			var avail []PrizeConfig
			var totalW int64
			for _, c := range cfgs {
				if excluded[c.PrizeID] {
					continue
				}
				if !c.IsPhysical || stocks[c.PrizeID].Stock > 0 {
					avail = append(avail, c)
					totalW += c.WeightBP
				}
			}
			if len(avail) == 0 || totalW == 0 {
				return thanks, false, "", nil
			}
			cand, err := PickPrize(avail, s.roll(totalW))
			if err != nil {
				return PrizeConfig{}, false, "", err
			}
			if !cand.IsPhysical {
				return cand, false, "", nil
			}
			_, _, err = s.inv.Deduct(ctx, cand.PrizeID, "DEDUCT_"+orderNo, "抽奖中奖扣减")
			if errors.Is(err, inventory.ErrOutOfStock) {
				excluded[cand.PrizeID] = true
				continue
			}
			return cand, false, "", err
		}
		return thanks, false, "", nil

	default: // Strategy C
		if !preRolled.IsPhysical {
			return preRolled, false, "", nil
		}
		_, _, err := s.inv.Deduct(ctx, preRolled.PrizeID, "DEDUCT_"+orderNo, "抽奖中奖扣减")
		return preRolled, false, "", err
	}
}

// compensate refunds already-deducted points (Saga compensation) and records FAILED_REFUNDED.
func (s *Service) compensate(ctx context.Context, memberID int64, orderNo string, drawCost int64, strategy string, now time.Time, reason string) (DrawResult, error) {
	newBal, _, rerr := s.points.Refund(ctx, memberID, drawCost, "AUTO_REFUND_"+orderNo, points.TypeAutoRefund, "系统异常自动退还积分")
	if rerr != nil {
		return DrawResult{}, fmt.Errorf("auto refund failed after %s: %w", reason, rerr)
	}
	ord := DrawOrder{
		OrderNo: orderNo, MemberID: memberID, PrizeName: "抽奖异常（已自动退分）", Tier: "异常退款",
		CostPoints: drawCost, Status: StatusFailedRefunded, Strategy: strategy, FailReason: reason, CreatedAt: now,
	}
	if err := s.insertOrder(ctx, ord); err != nil {
		return DrawResult{}, err
	}
	return DrawResult{Order: ord, Balance: newBal, Note: "系统异常，已自动退还 100 积分"}, nil
}

// RefundOrder handles user-initiated refund (R4) with atomic state transition to prevent double-refund.
func (s *Service) RefundOrder(ctx context.Context, memberID int64, orderNo string) (DrawResult, error) {
	ok, err := s.tryMarkRefunding(ctx, memberID, orderNo)
	if err != nil {
		return DrawResult{}, err
	}
	if !ok {
		return DrawResult{}, ErrCannotRefund
	}
	ord, err := s.getOrder(ctx, orderNo)
	if err != nil {
		return DrawResult{}, err
	}
	if _, _, err := s.inv.Restore(ctx, ord.PrizeID, "RESTORE_"+orderNo, "会员主动退货回补库存"); err != nil {
		return DrawResult{}, fmt.Errorf("restore inventory failed: %w", err)
	}
	newBal, _, err := s.points.Refund(ctx, memberID, ord.CostPoints, "USER_REFUND_"+orderNo, points.TypeUserRefund, "会员主动退款退还积分")
	if err != nil {
		return DrawResult{}, fmt.Errorf("refund points failed: %w", err)
	}
	if err := s.markOrderStatus(ctx, orderNo, StatusRefunded); err != nil {
		return DrawResult{}, err
	}
	ord.Status = StatusRefunded
	return DrawResult{Order: ord, Balance: newBal, Note: "已退还 100 积分并回补奖品库存"}, nil
}

func findThanks(cfgs []PrizeConfig) PrizeConfig {
	for _, c := range cfgs {
		if !c.IsPhysical {
			return c
		}
	}
	return cfgs[len(cfgs)-1]
}
