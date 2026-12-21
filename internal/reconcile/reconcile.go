package reconcile

import (
	"context"
	"fmt"

	"miniso-yoyo-lottery/internal/inventory"
	"miniso-yoyo-lottery/internal/lottery"
	"miniso-yoyo-lottery/internal/member"
	"miniso-yoyo-lottery/internal/points"
)

type CheckItem struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail"`
}

type Report struct {
	OK            bool                    `json:"ok"`
	MemberCount   int64                   `json:"member_count"`
	PointsSummary points.Summary          `json:"points_summary"`
	InvSummary    []inventory.SummaryItem `json:"inventory_summary"`
	LotSummary    lottery.Summary         `json:"lottery_summary"`
	Checks        []CheckItem             `json:"checks"`
}

// Check verifies 4-way consistency across member, points, inventory, and lottery services.
func Check(ctx context.Context, mem *member.Service, pts *points.Service, inv *inventory.Service, lot *lottery.Service) (Report, error) {
	mc, err := mem.Count(ctx)
	if err != nil {
		return Report{}, err
	}
	ps, err := pts.Summary(ctx)
	if err != nil {
		return Report{}, err
	}
	is, err := inv.Summary(ctx)
	if err != nil {
		return Report{}, err
	}
	ls, err := lot.Summary(ctx)
	if err != nil {
		return Report{}, err
	}

	checks := make([]CheckItem, 0, 5)

	// 1. Account balance total == sum of all point ledgers
	c1 := ps.TotalBalance == ps.TotalLedgerSum
	checks = append(checks, CheckItem{
		Name:   "积分账户总额 == 积分流水汇总",
		Pass:   c1,
		Detail: fmt.Sprintf("账户总额=%d, 流水汇总=%d", ps.TotalBalance, ps.TotalLedgerSum),
	})

	// 2. Register grant == member count * 1000
	expectedGrant := mc * lottery.DefaultRegisterBonus
	c2 := ps.TotalRegisterGrant == expectedGrant
	checks = append(checks, CheckItem{
		Name:   "注册赠分总额 == 会员数 × 1000",
		Pass:   c2,
		Detail: fmt.Sprintf("实发=%d, 理论(%d×1000)=%d", ps.TotalRegisterGrant, mc, expectedGrant),
	})

	// 3. Net spent points == effective draw count * 100
	netSpent := ps.TotalDrawDeduct - ps.TotalAutoRefund - ps.TotalUserRefund
	expectedSpent := ls.EffectiveDrawCount * lottery.DefaultDrawCost
	c3 := netSpent == expectedSpent
	checks = append(checks, CheckItem{
		Name:   "净扣积分 == 有效抽奖单数 × 100",
		Pass:   c3,
		Detail: fmt.Sprintf("净扣=%d (扣%d - 自动退%d - 主动退%d), 有效单%d×100=%d", netSpent, ps.TotalDrawDeduct, ps.TotalAutoRefund, ps.TotalUserRefund, ls.EffectiveDrawCount, expectedSpent),
	})

	// 4. Inventory deducted == WON_UNSHIPPED physical orders per prize
	invOK := true
	invDetail := ""
	for _, it := range is {
		if !it.IsPhysical {
			continue
		}
		ordCnt := ls.IssuedByPrize[it.PrizeID]
		if it.Issued != ordCnt || it.Stock < 0 {
			invOK = false
		}
		if invDetail != "" {
			invDetail += "; "
		}
		invDetail += fmt.Sprintf("%s: 库存扣减=%d vs 有效中奖单=%d (余=%d)", it.Tier, it.Issued, ordCnt, it.Stock)
	}
	checks = append(checks, CheckItem{
		Name:   "库存扣减量 == 有效实物中奖单数（且无负库存）",
		Pass:   invOK,
		Detail: invDetail,
	})

	// 5. Total draw order count integrity
	c5 := ls.TotalOrders == ls.EffectiveDrawCount+ls.FailedRefundedCount+ls.RefundedCount
	checks = append(checks, CheckItem{
		Name:   "抽奖订单总数口径闭合",
		Pass:   c5,
		Detail: fmt.Sprintf("总单=%d (有效=%d + 异常自动退=%d + 主动退=%d)", ls.TotalOrders, ls.EffectiveDrawCount, ls.FailedRefundedCount, ls.RefundedCount),
	})

	allOK := true
	for _, c := range checks {
		if !c.Pass {
			allOK = false
		}
	}
	return Report{
		OK:            allOK,
		MemberCount:   mc,
		PointsSummary: ps,
		InvSummary:    is,
		LotSummary:    ls,
		Checks:        checks,
	}, nil
}
