package lottery

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"math/big"
	"sync"
	"time"

	"miniso-yoyo-lottery/internal/inventory"
	"miniso-yoyo-lottery/internal/member"
	"miniso-yoyo-lottery/internal/points"
	"miniso-yoyo-lottery/internal/sqliteutil"
)

// Service owns lottery.db exclusively and orchestrates member, points, and inventory
// solely through their public Go APIs (zero cross-DB SQL or shared transactions).
type Service struct {
	db      *sql.DB
	member  *member.Service
	points  *points.Service
	inv     *inventory.Service
	rngMu   sync.Mutex
	randInt func(max int64) int64
}

func NewService(dbPath string, memSvc *member.Service, ptsSvc *points.Service, invSvc *inventory.Service) (*Service, error) {
	conn, err := sqliteutil.Open(dbPath)
	if err != nil {
		return nil, err
	}
	s := &Service{db: conn, member: memSvc, points: ptsSvc, inv: invSvc, randInt: cryptoRandInt64}
	if err := s.migrate(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := s.seedIfEmpty(context.Background()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return s, nil
}

func (s *Service) Close() error { return s.db.Close() }

// SetRandFunc overrides the RNG (used for deterministic unit tests and simulations).
func (s *Service) SetRandFunc(fn func(max int64) int64) {
	s.rngMu.Lock()
	defer s.rngMu.Unlock()
	if fn == nil {
		s.randInt = cryptoRandInt64
	} else {
		s.randInt = fn
	}
}

func (s *Service) roll(max int64) int64 {
	s.rngMu.Lock()
	fn := s.randInt
	s.rngMu.Unlock()
	return fn(max)
}

func cryptoRandInt64(max int64) int64 {
	n, err := rand.Int(rand.Reader, big.NewInt(max))
	if err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return n.Int64()
}

func (s *Service) SetStrategy(ctx context.Context, strategy string) error {
	if strategy != StrategyA && strategy != StrategyB && strategy != StrategyC {
		return ErrInvalidStrategy
	}
	return s.updateConfigField(ctx, "strategy", strategy)
}

func (s *Service) SetActivityStatus(ctx context.Context, status string) error {
	if status != ActivityOpen && status != ActivityStopped {
		return ErrInvalidStatus
	}
	return s.updateConfigField(ctx, "status", status)
}

// Register creates a member in member.db and idempotently grants 1000 points in points.db.
func (s *Service) Register(ctx context.Context, phone, nickname string) (member.Member, int64, error) {
	m, err := s.member.Register(ctx, phone, nickname)
	if err != nil {
		return member.Member{}, 0, err
	}
	bizNo := fmt.Sprintf("REG_%d", m.ID)
	bal, _, err := s.points.Grant(ctx, m.ID, DefaultRegisterBonus, bizNo, points.TypeRegisterGrant, "新会员注册赠送积分")
	if err != nil {
		return m, 0, fmt.Errorf("grant register bonus failed: %w", err)
	}
	return m, bal, nil
}

func (s *Service) GetPoolStatus(ctx context.Context) (PoolStatus, error) {
	strategy, actStatus, drawCost, err := s.getConfig(ctx)
	if err != nil {
		return PoolStatus{}, err
	}
	cfgs, err := s.listPrizeConfigs(ctx)
	if err != nil {
		return PoolStatus{}, err
	}
	stocks, err := s.inv.GetMap(ctx)
	if err != nil {
		return PoolStatus{}, err
	}

	var remainingTotal, initTotal, availableWeight int64
	for _, c := range cfgs {
		st := stocks[c.PrizeID]
		if c.IsPhysical {
			initTotal += st.TotalStock
			if st.Stock > 0 {
				remainingTotal += st.Stock
				availableWeight += c.WeightBP
			}
		} else {
			availableWeight += c.WeightBP
		}
	}

	views := make([]PrizeView, 0, len(cfgs))
	for _, c := range cfgs {
		st := stocks[c.PrizeID]
		soldOut := c.IsPhysical && st.Stock <= 0
		effBP := c.WeightBP
		if strategy == StrategyB {
			if soldOut {
				effBP = 0
			} else if availableWeight > 0 {
				effBP = (c.WeightBP * TotalWeightBP) / availableWeight
			}
		}
		views = append(views, PrizeView{
			PrizeID: c.PrizeID, Name: c.Name, Tier: c.Tier, IsPhysical: c.IsPhysical,
			BaseWeightBP: c.WeightBP, EffectiveWeightBP: effBP,
			TotalStock: st.TotalStock, Stock: st.Stock, SoldOut: soldOut, SortOrder: c.SortOrder,
		})
	}
	// Adjust rounding remainder so displayed Strategy B basis points sum to 10000.
	if strategy == StrategyB && len(views) > 0 {
		var sum int64
		lastIdx := -1
		for i := range views {
			if !views[i].SoldOut {
				sum += views[i].EffectiveWeightBP
				lastIdx = i
			}
		}
		if lastIdx >= 0 && sum != TotalWeightBP {
			views[lastIdx].EffectiveWeightBP += TotalWeightBP - sum
		}
	}

	return PoolStatus{
		Strategy: strategy, ActivityStatus: actStatus, DrawCost: drawCost,
		AllPhysicalSoldOut: remainingTotal == 0, InjectFault: s.inv.IsInjectFault(),
		PhysicalRemaining: remainingTotal, PhysicalTotal: initTotal, Prizes: views,
	}, nil
}

func (s *Service) ResetDemo(ctx context.Context) error {
	if err := s.member.Reset(ctx); err != nil {
		return err
	}
	if err := s.points.Reset(ctx); err != nil {
		return err
	}
	if err := s.inv.Reset(ctx, DefaultInventoryItems()); err != nil {
		return err
	}
	s.inv.SetInjectFault(false)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM draw_orders; UPDATE activity_config SET status = ?, updated_at = ? WHERE id = 1;`,
		ActivityOpen, now,
	)
	return err
}
