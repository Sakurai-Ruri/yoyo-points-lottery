package lottery

import (
	"context"
	"fmt"
	"time"
)

func (s *Service) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS activity_config (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			strategy TEXT NOT NULL,
			status TEXT NOT NULL,
			draw_cost INTEGER NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS prize_configs (
			prize_id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			tier TEXT NOT NULL,
			is_physical INTEGER NOT NULL,
			weight_bp INTEGER NOT NULL,
			init_stock INTEGER NOT NULL,
			sort_order INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS draw_orders (
			order_no TEXT PRIMARY KEY,
			member_id INTEGER NOT NULL,
			prize_id TEXT NOT NULL,
			prize_name TEXT NOT NULL,
			tier TEXT NOT NULL,
			is_physical INTEGER NOT NULL,
			cost_points INTEGER NOT NULL,
			status TEXT NOT NULL,
			strategy TEXT NOT NULL,
			fail_reason TEXT NOT NULL DEFAULT '',
			downgraded INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_draw_orders_member ON draw_orders(member_id, created_at DESC);`,
	}
	for _, ddl := range stmts {
		if _, err := s.db.Exec(ddl); err != nil {
			return fmt.Errorf("lottery migrate: %w", err)
		}
	}
	return nil
}

func (s *Service) seedIfEmpty(ctx context.Context) error {
	var cnt int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_config`).Scan(&cnt); err != nil {
		return err
	}
	if cnt == 0 {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO activity_config (id, strategy, status, draw_cost, updated_at) VALUES (1, ?, ?, ?, ?)`,
			StrategyB, ActivityOpen, DefaultDrawCost, now,
		); err != nil {
			return err
		}
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM prize_configs`).Scan(&cnt); err != nil {
		return err
	}
	if cnt == 0 {
		for _, p := range DefaultPrizes() {
			isPhys := boolToInt(p.IsPhysical)
			if _, err := s.db.ExecContext(ctx,
				`INSERT INTO prize_configs (prize_id, name, tier, is_physical, weight_bp, init_stock, sort_order) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				p.PrizeID, p.Name, p.Tier, isPhys, p.WeightBP, p.InitStock, p.SortOrder,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) getConfig(ctx context.Context) (strategy, status string, drawCost int64, err error) {
	err = s.db.QueryRowContext(ctx,
		`SELECT strategy, status, draw_cost FROM activity_config WHERE id = 1`,
	).Scan(&strategy, &status, &drawCost)
	return
}

func (s *Service) updateConfigField(ctx context.Context, column, value string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	query := fmt.Sprintf(`UPDATE activity_config SET %s = ?, updated_at = ? WHERE id = 1`, column)
	_, err := s.db.ExecContext(ctx, query, value, now)
	return err
}

func (s *Service) listPrizeConfigs(ctx context.Context) ([]PrizeConfig, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT prize_id, name, tier, is_physical, weight_bp, init_stock, sort_order FROM prize_configs ORDER BY sort_order ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PrizeConfig
	for rows.Next() {
		var p PrizeConfig
		var isPhys int
		if err := rows.Scan(&p.PrizeID, &p.Name, &p.Tier, &isPhys, &p.WeightBP, &p.InitStock, &p.SortOrder); err != nil {
			return nil, err
		}
		p.IsPhysical = isPhys == 1
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) insertOrder(ctx context.Context, o DrawOrder) error {
	ts := o.CreatedAt.Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO draw_orders (order_no, member_id, prize_id, prize_name, tier, is_physical, cost_points, status, strategy, fail_reason, downgraded, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		o.OrderNo, o.MemberID, o.PrizeID, o.PrizeName, o.Tier, boolToInt(o.IsPhysical),
		o.CostPoints, o.Status, o.Strategy, o.FailReason, boolToInt(o.Downgraded), ts, ts,
	)
	return err
}

func (s *Service) tryMarkRefunding(ctx context.Context, memberID int64, orderNo string) (bool, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx,
		`UPDATE draw_orders SET status = ?, updated_at = ?
		 WHERE order_no = ? AND member_id = ? AND status = ? AND is_physical = 1`,
		StatusRefunding, now, orderNo, memberID, StatusWonUnshipped,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	return affected == 1, err
}

func (s *Service) markOrderStatus(ctx context.Context, orderNo, status string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE draw_orders SET status = ?, updated_at = ? WHERE order_no = ?`,
		status, time.Now().UTC().Format(time.RFC3339Nano), orderNo,
	)
	return err
}

func (s *Service) getOrder(ctx context.Context, orderNo string) (DrawOrder, error) {
	var o DrawOrder
	var isPhys, dg int
	var ts string
	err := s.db.QueryRowContext(ctx,
		`SELECT order_no, member_id, prize_id, prize_name, tier, is_physical, cost_points, status, strategy, fail_reason, downgraded, created_at
		 FROM draw_orders WHERE order_no = ?`, orderNo,
	).Scan(&o.OrderNo, &o.MemberID, &o.PrizeID, &o.PrizeName, &o.Tier, &isPhys, &o.CostPoints, &o.Status, &o.Strategy, &o.FailReason, &dg, &ts)
	if err != nil {
		return DrawOrder{}, err
	}
	o.IsPhysical = isPhys == 1
	o.Downgraded = dg == 1
	o.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
	return o, nil
}

func (s *Service) ListOrdersByMember(ctx context.Context, memberID int64, limit int) ([]DrawOrder, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT order_no, member_id, prize_id, prize_name, tier, is_physical, cost_points, status, strategy, fail_reason, downgraded, created_at
		 FROM draw_orders WHERE member_id = ? ORDER BY created_at DESC LIMIT ?`, memberID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]DrawOrder, 0)
	for rows.Next() {
		var o DrawOrder
		var isPhys, dg int
		var ts string
		if err := rows.Scan(&o.OrderNo, &o.MemberID, &o.PrizeID, &o.PrizeName, &o.Tier, &isPhys, &o.CostPoints, &o.Status, &o.Strategy, &o.FailReason, &dg, &ts); err != nil {
			return nil, err
		}
		o.IsPhysical = isPhys == 1
		o.Downgraded = dg == 1
		o.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Service) Summary(ctx context.Context) (Summary, error) {
	var sum Summary
	sum.IssuedByPrize = make(map[string]int64)
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN status IN ('WON_UNSHIPPED', 'THANKS') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'WON_UNSHIPPED' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'THANKS' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'FAILED_REFUNDED' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'REFUNDED' THEN 1 ELSE 0 END), 0)
		FROM draw_orders
	`).Scan(&sum.TotalOrders, &sum.EffectiveDrawCount, &sum.WonUnshippedCount, &sum.ThanksCount, &sum.FailedRefundedCount, &sum.RefundedCount)
	if err != nil {
		return Summary{}, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT prize_id, COUNT(*) FROM draw_orders WHERE status = 'WON_UNSHIPPED' AND is_physical = 1 GROUP BY prize_id`,
	)
	if err != nil {
		return Summary{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid string
		var c int64
		if err := rows.Scan(&pid, &c); err != nil {
			return Summary{}, err
		}
		sum.IssuedByPrize[pid] = c
	}
	return sum, rows.Err()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
