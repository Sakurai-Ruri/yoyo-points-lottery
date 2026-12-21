package lottery

import (
	"errors"
	"time"

	"miniso-yoyo-lottery/internal/inventory"
)

const (
	StrategyA = "A" // Keep static odds; downgrade out-of-stock win to THANKS.
	StrategyB = "B" // Renormalize odds across in-stock prizes (transparent live lottery box, default).
	StrategyC = "C" // Refuse draw without deducting points when drawn/remaining physical prize is sold out.

	ActivityOpen    = "OPEN"
	ActivityStopped = "STOPPED"

	StatusInit           = "INIT"
	StatusWonUnshipped   = "WON_UNSHIPPED"
	StatusThanks         = "THANKS"
	StatusFailedRefunded = "FAILED_REFUNDED"
	StatusRefunding      = "REFUNDING"
	StatusRefunded       = "REFUNDED"

	DefaultRegisterBonus int64 = 1000
	DefaultDrawCost      int64 = 100
	TotalWeightBP        int64 = 10000
)

var (
	ErrActivityStopped = errors.New("活动已由运营暂停/停止")
	ErrSoldOut         = errors.New("奖品已抢光（策略C：未扣减积分）")
	ErrCannotRefund    = errors.New("该订单不可退款（仅限已中奖且未发货的实物订单，且不可重复退款）")
	ErrInvalidStrategy = errors.New("策略仅支持 A / B / C")
	ErrInvalidStatus   = errors.New("活动状态仅支持 OPEN / STOPPED")
)

type PrizeConfig struct {
	PrizeID    string `json:"prize_id"`
	Name       string `json:"name"`
	Tier       string `json:"tier"`
	IsPhysical bool   `json:"is_physical"`
	WeightBP   int64  `json:"weight_bp"` // Basis points out of 10000
	InitStock  int64  `json:"init_stock"`
	SortOrder  int    `json:"sort_order"`
}

func DefaultPrizes() []PrizeConfig {
	return []PrizeConfig{
		{PrizeID: "p1", Name: "YOYO 幻彩限定大娃", Tier: "一等奖", IsPhysical: true, WeightBP: 100, InitStock: 3, SortOrder: 1},
		{PrizeID: "p2", Name: "YOYO 奏响心愿搪胶毛绒", Tier: "二等奖", IsPhysical: true, WeightBP: 500, InitStock: 20, SortOrder: 2},
		{PrizeID: "p3", Name: "YOYO 萌趣歪头盲盒", Tier: "三等奖", IsPhysical: true, WeightBP: 2000, InitStock: 200, SortOrder: 3},
		{PrizeID: "p4", Name: "YOYO 每日治愈签", Tier: "谢谢参与", IsPhysical: false, WeightBP: 7400, InitStock: -1, SortOrder: 4},
	}
}

func DefaultInventoryItems() []inventory.InitItem {
	ps := DefaultPrizes()
	out := make([]inventory.InitItem, 0, len(ps))
	for _, p := range ps {
		out = append(out, inventory.InitItem{
			PrizeID:    p.PrizeID,
			Name:       p.Name,
			Tier:       p.Tier,
			IsPhysical: p.IsPhysical,
			TotalStock: p.InitStock,
		})
	}
	return out
}

type PrizeView struct {
	PrizeID           string `json:"prize_id"`
	Name              string `json:"name"`
	Tier              string `json:"tier"`
	IsPhysical        bool   `json:"is_physical"`
	BaseWeightBP      int64  `json:"base_weight_bp"`
	EffectiveWeightBP int64  `json:"effective_weight_bp"`
	TotalStock        int64  `json:"total_stock"`
	Stock             int64  `json:"stock"`
	SoldOut           bool   `json:"sold_out"`
	SortOrder         int    `json:"sort_order"`
}

type PoolStatus struct {
	Strategy           string      `json:"strategy"`
	ActivityStatus     string      `json:"activity_status"`
	DrawCost           int64       `json:"draw_cost"`
	AllPhysicalSoldOut bool        `json:"all_physical_sold_out"`
	InjectFault        bool        `json:"inject_fault"`
	PhysicalRemaining  int64       `json:"physical_remaining"`
	PhysicalTotal      int64       `json:"physical_total"`
	Prizes             []PrizeView `json:"prizes"`
}

type DrawOrder struct {
	OrderNo    string    `json:"order_no"`
	MemberID   int64     `json:"member_id"`
	PrizeID    string    `json:"prize_id"`
	PrizeName  string    `json:"prize_name"`
	Tier       string    `json:"tier"`
	IsPhysical bool      `json:"is_physical"`
	CostPoints int64     `json:"cost_points"`
	Status     string    `json:"status"`
	Strategy   string    `json:"strategy"`
	FailReason string    `json:"fail_reason,omitempty"`
	Downgraded bool      `json:"downgraded,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type DrawResult struct {
	Order   DrawOrder `json:"order"`
	Balance int64     `json:"balance"`
	Note    string    `json:"note,omitempty"`
}

type Summary struct {
	TotalOrders         int64            `json:"total_orders"`
	EffectiveDrawCount  int64            `json:"effective_draw_count"` // excludes FAILED_REFUNDED & REFUNDED
	WonUnshippedCount   int64            `json:"won_unshipped_count"`
	ThanksCount         int64            `json:"thanks_count"`
	FailedRefundedCount int64            `json:"failed_refunded_count"`
	RefundedCount       int64            `json:"refunded_count"`
	IssuedByPrize       map[string]int64 `json:"issued_by_prize"`
}
